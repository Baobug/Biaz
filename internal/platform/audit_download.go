package platform

import (
	"bufio"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"baiz/internal/host"
	"baiz/internal/traffic"
)

func (s *Store) downloadRows(w http.ResponseWriter, r *http.Request, name, media, statement string, args []any, encode func(io.Writer, *sql.Rows) error) {
	db, err := sql.Open("sqlite3", host.SQLiteURI(filepath.Join(s.Root, "baiz.sqlite"), "mode=ro&_busy_timeout=5000"))
	if err != nil {
		respond(w, 500, nil, err)
		return
	}
	defer db.Close()
	file, err := os.CreateTemp("", "baiz-audit-*")
	if err != nil {
		respond(w, 500, nil, err)
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	rows, err := db.QueryContext(r.Context(), statement, args...)
	if err == nil {
		buffer := bufio.NewWriter(file)
		err = encode(buffer, rows)
		rows.Close()
		if err == nil {
			err = buffer.Flush()
		}
	}
	if err != nil {
		respond(w, 500, nil, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, name, time.Time{}, file)
}

func writeJSONRows(dest io.Writer, rows *sql.Rows) error {
	encoder := json.NewEncoder(dest)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := encoder.Encode(json.RawMessage(raw)); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) exportTraffic(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	pid, tid := query.Get("project_id"), query.Get("task_id")
	if pid == "" {
		respond(w, 400, nil, bad("请先选择项目"))
		return
	}
	if err := s.transaction(func(tx *sql.Tx) error { _, _, err := contextInTx(tx, pid, tid, false); return err }); err != nil {
		respond(w, 400, nil, err)
		return
	}
	where := "project_id=?"
	args := []any{pid}
	for _, filter := range [][2]string{{"task_id", tid}, {"run_id", query.Get("run_id")}} {
		if filter[1] != "" {
			where += " AND " + filter[0] + "=?"
			args = append(args, filter[1])
		}
	}
	switch query.Get("format") {
	case "jsonl":
		s.downloadRows(w, r, "traffic-index.jsonl", "application/x-ndjson", "SELECT json_set(CAST(metadata AS TEXT),'$.state',state) FROM traffic WHERE "+where+" ORDER BY started_at,id", args, writeJSONRows)
	case "pcap":
		s.downloadRows(w, r, "device-ip.pcap", "application/vnd.tcpdump.pcap", "SELECT id,project_id,task_id,run_id,started_at,sealed FROM traffic WHERE "+where+" AND method='PACKET' AND json_extract(metadata,'$.source')='device_packet' ORDER BY started_at,id", args, s.writePacketRows)
	default:
		respond(w, 400, nil, bad("不支持的导出格式"))
	}
}

func (s *Store) writePacketRows(dest io.Writer, rows *sql.Rows) error {
	order := binary.LittleEndian
	header := []uint32{0xa1b2c3d4, 0x00040002, 0, 0, 4096, 101}
	if err := binary.Write(dest, order, header); err != nil {
		return err
	}
	count := 0
	for rows.Next() {
		var flow, project, task, run, stamp string
		var sealed []byte
		if err := rows.Scan(&flow, &project, &task, &run, &stamp, &sealed); err != nil {
			return err
		}
		nonce := s.aead.NonceSize()
		if len(sealed) < nonce {
			return bad("流量记录损坏")
		}
		raw, err := s.aead.Open(nil, sealed[:nonce], sealed[nonce:], []byte(flow+":"+project+":"+task+":"+run))
		if err != nil {
			return err
		}
		var exchange traffic.Exchange
		if err = json.Unmarshal(raw, &exchange); err != nil {
			return err
		}
		var packet struct {
			Body  []byte `json:"body_base64"`
			Bytes uint32 `json:"bytes"`
		}
		if err = json.Unmarshal(exchange.Request.Body, &packet); err != nil {
			return err
		}
		if len(packet.Body) == 0 {
			continue
		}
		if len(packet.Body) > 4096 || uint32(len(packet.Body)) > packet.Bytes || (packet.Body[0]>>4 != 4 && packet.Body[0]>>4 != 6) {
			return bad("原始 IP 包记录不合法")
		}
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return err
		}
		if err = binary.Write(dest, order, []uint32{uint32(at.Unix()), uint32(at.Nanosecond() / 1000), uint32(len(packet.Body)), packet.Bytes}); err != nil {
			return err
		}
		if _, err = dest.Write(packet.Body); err != nil {
			return err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count == 0 {
		return &Error{404, "该范围没有保存原始 IP 包，可导出流量索引"}
	}
	return nil
}
