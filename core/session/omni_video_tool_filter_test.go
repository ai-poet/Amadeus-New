package session

import (
	"context"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/session/intent"
)

// videoFilterFakeTool 是只实现 Info 的本地工具替身，避免依赖设备 MCP 连接。
type videoFilterFakeTool struct {
	name string
}

func (f *videoFilterFakeTool) Info(context.Context) (*intent.ToolInfo, error) {
	return &intent.ToolInfo{Name: f.name, Description: "fake tool"}, nil
}

func (f *videoFilterFakeTool) InvokableRun(context.Context, string) (string, error) {
	return "{}", nil
}

func videoFilterToolSet() map[string]intent.InvokableTool {
	return map[string]intent.InvokableTool{
		"self.camera.take_photo":   &videoFilterFakeTool{name: "self.camera.take_photo"},
		"self_camera_take_photo":   &videoFilterFakeTool{name: "self_camera_take_photo"},
		"self.camera.record_video": &videoFilterFakeTool{name: "self.camera.record_video"},
		"self.audio.set_volume":    &videoFilterFakeTool{name: "self.audio.set_volume"},
		"get_time":                 &videoFilterFakeTool{name: "get_time"},
	}
}

func TestFilterVideoCallToolsHidesTakePhotoOnlyDuringVideoCall(t *testing.T) {
	all := videoFilterToolSet()

	during := filterVideoCallTools(all, true)
	for _, hidden := range []string{"self.camera.take_photo", "self_camera_take_photo"} {
		if _, ok := during[hidden]; ok {
			t.Fatalf("视频通话中不应暴露 %s", hidden)
		}
	}
	for _, kept := range []string{"self.camera.record_video", "self.audio.set_volume", "get_time"} {
		if _, ok := during[kept]; !ok {
			t.Fatalf("视频通话中其它工具 %s 不应受影响", kept)
		}
	}
	if len(during) != 3 {
		t.Fatalf("视频通话中应剩 3 个工具，实际 %d", len(during))
	}
	// 不修改调用方传入的 map。
	if len(all) != 5 {
		t.Fatalf("入参工具表不应被修改，实际 %d", len(all))
	}
	if _, ok := all["self.camera.take_photo"]; !ok {
		t.Fatal("入参工具表被就地删除 self.camera.take_photo")
	}

	idle := filterVideoCallTools(all, false)
	if len(idle) != len(all) {
		t.Fatalf("非视频通话应保持全部工具，期望 %d 实际 %d", len(all), len(idle))
	}
	for name := range all {
		if _, ok := idle[name]; !ok {
			t.Fatalf("非视频通话缺少工具 %s", name)
		}
	}
}

func TestFilterVideoCallToolsHandlesNilMap(t *testing.T) {
	if got := filterVideoCallTools(nil, true); len(got) != 0 {
		t.Fatalf("nil map 应返回空 map，实际 %v", got)
	}
}
