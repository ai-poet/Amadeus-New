package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/ai-poet/amadeus-system-new/core/session"
)

// wavPCM returns only the first data chunk, never its RIFF padding or metadata.
func wavPCM(r io.ReadSeeker) (io.Reader, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	var header [12]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	if string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" {
		return nil, errors.New("expected a little-endian RIFF/WAVE file")
	}
	end, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	riffEnd := int64(binary.LittleEndian.Uint32(header[4:8])) + 8
	if riffEnd > end || riffEnd < 12 {
		return nil, errors.New("invalid RIFF size")
	}
	var fmtOK bool
	var dataStart, dataSize int64
	var chunk [8]byte
	for offset := int64(12); offset+8 <= riffEnd; {
		if _, err := r.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(r, chunk[:]); err != nil {
			return nil, err
		}
		size := int64(binary.LittleEndian.Uint32(chunk[4:]))
		body := offset + 8
		offset = body + size + size%2
		if offset > riffEnd {
			return nil, errors.New("truncated WAV chunk")
		}
		switch string(chunk[:4]) {
		case "fmt ":
			if size < 16 {
				return nil, errors.New("truncated WAV format")
			}
			var f [16]byte
			if _, err := io.ReadFull(r, f[:]); err != nil {
				return nil, err
			}
			if binary.LittleEndian.Uint16(f[:2]) != 1 || binary.LittleEndian.Uint16(f[2:4]) != 1 ||
				binary.LittleEndian.Uint32(f[4:8]) != session.InputSampleRate ||
				binary.LittleEndian.Uint16(f[12:14]) != 2 || binary.LittleEndian.Uint16(f[14:]) != 16 {
				return nil, fmt.Errorf("WAV must be 16 kHz mono PCM16 (convert with ffmpeg -ar 16000 -ac 1 -c:a pcm_s16le)")
			}
			fmtOK = true
		case "data":
			if dataStart == 0 {
				dataStart, dataSize = body, size
			}
		}
		if fmtOK && dataStart != 0 {
			break
		}
	}
	if !fmtOK || dataSize == 0 || dataSize%2 != 0 {
		return nil, errors.New("WAV must have a format chunk and non-empty, aligned PCM data")
	}
	if _, err := r.Seek(dataStart, io.SeekStart); err != nil {
		return nil, err
	}
	return io.LimitReader(r, dataSize), nil
}
