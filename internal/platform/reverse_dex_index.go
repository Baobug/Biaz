package platform

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Only read class definitions and their descriptor strings. Method/field
// listings and a Java VM are unnecessary for the initial class-to-DEX index.
// Decompression is streamed to a temporary file, not retained in Go's heap.
func writeDEXClassIndex(ctx context.Context, source, output string, log io.Writer) error {
	r, err := zip.OpenReader(source)
	if err != nil {
		return err
	}
	defer r.Close()
	f, err := os.OpenFile(filepath.Join(output, "classes.tsv"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 64<<10)
	if _, err = w.WriteString("class\tdex\n"); err != nil {
		return err
	}
	seen := map[string]bool{}
	total := 0
	for _, entry := range r.File {
		if !dexMember.MatchString(entry.Name) {
			continue
		}
		if seen[entry.Name] || len(seen) >= 256 || entry.UncompressedSize64 > 256<<20 {
			return fmt.Errorf("DEX 重复或超过索引预算")
		}
		seen[entry.Name] = true
		if err = ctx.Err(); err != nil {
			return err
		}
		in, e := entry.Open()
		if e != nil {
			return e
		}
		tmp, e := os.CreateTemp(output, ".dex-index-*")
		if e != nil {
			in.Close()
			return e
		}
		n, e := io.Copy(tmp, io.LimitReader(in, (256<<20)+1))
		in.Close()
		if e == nil && (n > 256<<20 || uint64(n) != entry.UncompressedSize64) {
			e = fmt.Errorf("DEX 大小不匹配")
		}
		if e == nil {
			e = indexDEXClasses(ctx, tmp, n, func(class string) error {
				total++
				if total > 2000000 {
					return fmt.Errorf("类索引超过200万条")
				}
				_, e := fmt.Fprintf(w, "%s\t%s\n", class, entry.Name)
				return e
			})
		}
		tmp.Close()
		os.Remove(tmp.Name())
		if e != nil {
			return fmt.Errorf("%s: %w", entry.Name, e)
		}
	}
	if len(seen) == 0 {
		return fmt.Errorf("APK 没有标准 classes*.dex；未生成空覆盖结论")
	}
	if err = w.Flush(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(log, "DEX class index: %d classes in %d DEX files; classes.tsv (class\\tdex), no methods/fields\n", total, len(seen))
	return err
}

func indexDEXClasses(ctx context.Context, r io.ReaderAt, size int64, emit func(string) error) error {
	var h [112]byte
	if _, err := r.ReadAt(h[:], 0); err != nil {
		return err
	}
	version := string(h[4:7])
	if string(h[:4]) != "dex\n" || h[7] != 0 || version < "035" || version > "040" || binary.LittleEndian.Uint32(h[40:44]) != 0x12345678 || int64(binary.LittleEndian.Uint32(h[32:36])) != size || binary.LittleEndian.Uint32(h[36:40]) != 112 {
		return fmt.Errorf("DEX 头或版本不支持（支持035–040）")
	}
	stringsN, stringsOff := int64(binary.LittleEndian.Uint32(h[56:])), int64(binary.LittleEndian.Uint32(h[60:]))
	typesN, typesOff := int64(binary.LittleEndian.Uint32(h[64:])), int64(binary.LittleEndian.Uint32(h[68:]))
	classesN, classesOff := int64(binary.LittleEndian.Uint32(h[96:])), int64(binary.LittleEndian.Uint32(h[100:]))
	valid := func(off, n, stride int64) bool { return off >= 0 && off <= size && n >= 0 && n <= (size-off)/stride }
	if !valid(stringsOff, stringsN, 4) || !valid(typesOff, typesN, 4) || !valid(classesOff, classesN, 32) || classesN > 2000000 {
		return fmt.Errorf("DEX 索引表越界")
	}
	read32 := func(off int64) (int64, error) {
		var b [4]byte
		_, e := r.ReadAt(b[:], off)
		return int64(binary.LittleEndian.Uint32(b[:])), e
	}
	b := bufio.NewReaderSize(nil, 4096)
	for i := int64(0); i < classesN; i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		t, err := read32(classesOff + i*32)
		if err != nil {
			return err
		}
		if t >= typesN {
			return fmt.Errorf("DEX class type 越界")
		}
		s, err := read32(typesOff + t*4)
		if err != nil {
			return err
		}
		if s >= stringsN {
			return fmt.Errorf("DEX descriptor 越界")
		}
		off, err := read32(stringsOff + s*4)
		if err != nil {
			return err
		}
		if off >= size {
			return fmt.Errorf("DEX string offset 越界")
		}
		b.Reset(io.NewSectionReader(r, off, min(size-off, 4096)))
		// UTF-16 length is ULEB128. Descriptor text must terminate within 4KiB.
		for j := 0; j < 5; j++ {
			v, e := b.ReadByte()
			if e != nil {
				return e
			}
			if v&0x80 == 0 {
				break
			}
			if j == 4 {
				return fmt.Errorf("DEX ULEB128 无效")
			}
		}
		raw, err := b.ReadBytes(0)
		if err != nil {
			return fmt.Errorf("DEX 类名截断或超限")
		}
		name := string(raw[:len(raw)-1])
		if len(name) < 3 || name[0] != 'L' || name[len(name)-1] != ';' || !utf8.ValidString(name) || strings.ContainsAny(name, "\t\n\r") {
			return fmt.Errorf("DEX 类描述符无效")
		}
		if err = emit(strings.ReplaceAll(name[1:len(name)-1], "/", ".")); err != nil {
			return err
		}
	}
	return nil
}
