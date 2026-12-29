package main

import (
	"os"
	"strings"
	"testing"
)

func readFileString(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	// 统一换行成 \n：Windows 检出（autocrlf）下源码是 CRLF，测试里按 \n 切源码会失配
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}
