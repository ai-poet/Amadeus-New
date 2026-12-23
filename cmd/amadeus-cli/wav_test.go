package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

func testWAV(pcm []byte) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	b.Write(make([]byte, 4))
	b.WriteString("WAVE")
	chunk := func(name string, data []byte) {
		b.WriteString(name)
		_ = binary.Write(&b, binary.LittleEndian, uint32(len(data)))
		b.Write(data)
		if len(data)%2 != 0 {
			b.WriteByte(0)
		}
	}
	chunk("fmt ", []byte{1, 0, 1, 0, 128, 62, 0, 0, 0, 125, 0, 0, 2, 0, 16, 0})
	chunk("JUNK", []byte("odd"))
	chunk("data", pcm)
	chunk("LIST", []byte("metadata"))
	binary.LittleEndian.PutUint32(b.Bytes()[4:8], uint32(b.Len()-8))
	return b.Bytes()
}

func TestWAVPCMRepeat(t *testing.T) {
	pcm := []byte{1, 2, 3, 4}
	wav := bytes.NewReader(testWAV(pcm))
	for range 2 {
		r, err := wavPCM(wav)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, pcm) {
			t.Fatalf("pcm=%x err=%v", got, err)
		}
	}
}

func TestWAVPCMRejectsInvalid(t *testing.T) {
	for name, offset := range map[string]int{"riff": 0, "format": 20, "stereo": 22, "rate": 24, "alignment": 32, "bits": 34, "data": 48} {
		t.Run(name, func(t *testing.T) {
			wav := testWAV([]byte{1, 2})
			wav[offset]++
			if _, err := wavPCM(bytes.NewReader(wav)); err == nil {
				t.Fatal("invalid WAV accepted")
			}
		})
	}
	for _, wav := range [][]byte{nil, testWAV(nil), testWAV([]byte{1}), testWAV([]byte{1, 2})[:57]} {
		if _, err := wavPCM(bytes.NewReader(wav)); err == nil {
			t.Fatal("missing, truncated or odd-length PCM accepted")
		}
	}
}
