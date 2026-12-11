// Command mkico packs PNG files into a Windows .ico. Each PNG is stored
// as it is, which Windows Vista and later read.
//
//	go run ./assets/internal/mkico out.ico 16.png 32.png 48.png 256.png
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/png"
	"os"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: mkico out.ico in.png...")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "mkico:", err)
		os.Exit(1)
	}
}

func run(out string, in []string) error {
	type entry struct {
		w, h int
		data []byte
	}
	var entries []entry
	for _, name := range in {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if cfg.Width > 256 || cfg.Height > 256 {
			return fmt.Errorf("%s: an icon image is at most 256 pixels", name)
		}
		entries = append(entries, entry{cfg.Width, cfg.Height, data})
	}
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, []uint16{0, 1, uint16(len(entries))})
	offset := 6 + 16*len(entries)
	for _, e := range entries {
		// 256 is written as 0.
		buf.Write([]byte{byte(e.w), byte(e.h), 0, 0})
		binary.Write(&buf, binary.LittleEndian, []uint16{1, 32})
		binary.Write(&buf, binary.LittleEndian, []uint32{uint32(len(e.data)), uint32(offset)})
		offset += len(e.data)
	}
	for _, e := range entries {
		buf.Write(e.data)
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}
