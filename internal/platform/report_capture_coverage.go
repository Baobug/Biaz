package platform

import (
	"database/sql"
	"fmt"
)

type reportCaptureCoverage struct {
	Records           int `json:"records"`
	HTTPPlaintext     int `json:"http_plaintext"`
	HTTPSPlaintext    int `json:"https_plaintext"`
	UpgradeHandshakes int `json:"upgrade_handshakes"`
	OpaqueTLS         int `json:"opaque_tls"`
	UnsupportedIPv6   int `json:"unsupported_ipv6"`
	BlockedUDP        int `json:"blocked_udp"`
	FragmentOrHeader  int `json:"fragment_or_header"`
	OtherProtocol     int `json:"other_protocol"`
}

// Count saved device-origin observations across this task's runs. The
// collector updates a single traffic row throughout an exchange, and can
// record many VPN packet diagnostics for the same connection.
func reportDeviceCaptureCoverage(tx *sql.Tx, t Task) (*reportCaptureCoverage, error) {
	usesDevice := t.DeviceTraffic || t.DeviceCapture != nil || (t.DeviceSerial != "" && len(taskSampleIDs(t)) > 0)
	if t.Mode == "simulation" || !usesDevice {
		return nil, nil
	}
	query := `WITH observations AS (
		SELECT json_extract(metadata,'$.source') AS source, json_extract(metadata,'$.scheme') AS scheme,
			` + trafficPayloadSQL() + ` AS payload, method, status, state
		FROM traffic WHERE project_id=? AND task_id=?
	)
	SELECT count(*),
		count(*) FILTER (WHERE source='device' AND scheme='http' AND payload='http_plaintext' AND state='completed' AND status!=101),
		count(*) FILTER (WHERE source='device' AND scheme='https' AND payload='http_plaintext' AND state='completed' AND status!=101),
		count(*) FILTER (WHERE source='device' AND scheme IN ('http','https') AND status=101),
		count(*) FILTER (WHERE source='device' AND scheme='https' AND state='opaque' AND payload='tls_ciphertext'),
		count(*) FILTER (WHERE source='device_packet' AND method='PACKET' AND state='unsupported_ipv6'),
		count(*) FILTER (WHERE source='device_packet' AND method='PACKET' AND state='blocked_udp'),
		count(*) FILTER (WHERE source='device_packet' AND method='PACKET' AND state='unsupported_fragment'),
		count(*) FILTER (WHERE source='device_packet' AND method='PACKET' AND state='unsupported_protocol')
	FROM observations WHERE source IN ('device','device_packet')`
	var counts reportCaptureCoverage
	err := tx.QueryRow(query, t.ProjectID, t.ID).Scan(&counts.Records, &counts.HTTPPlaintext,
		&counts.HTTPSPlaintext, &counts.UpgradeHandshakes, &counts.OpaqueTLS, &counts.UnsupportedIPv6,
		&counts.BlockedUDP, &counts.FragmentOrHeader, &counts.OtherProtocol)
	if err != nil {
		return nil, err
	}
	return &counts, nil
}

func (c *reportCaptureCoverage) summary() string {
	if c.Records == 0 {
		return "当前任务尚无标记为设备代理或设备 VPN 的流量记录，协议覆盖情况未知。"
	}
	return fmt.Sprintf("本任务留存的设备流量中，完成的 HTTP 明文交换 %d 条，HTTPS 明文交换 %d 条，仅记录协议升级握手 %d 条，TLS 密文记录 %d 条。采集器记录的阻断数据包事件包括 IPv6 %d 次、UDP %d 次、分片或报头异常 %d 次、其他不支持协议 %d 次。同一连接可产生多次事件。",
		c.HTTPPlaintext, c.HTTPSPlaintext, c.UpgradeHandshakes, c.OpaqueTLS, c.UnsupportedIPv6, c.BlockedUDP, c.FragmentOrHeader, c.OtherProtocol)
}
