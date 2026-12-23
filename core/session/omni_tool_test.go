package session

import (
	"context"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/session/intent"
)

type omniFakeTool struct {
	name      string
	arguments string
}

func (f *omniFakeTool) Info(context.Context) (*intent.ToolInfo, error) {
	return &intent.ToolInfo{Name: f.name, Description: "fake tool"}, nil
}

func (f *omniFakeTool) InvokableRun(ctx context.Context, arguments string) (string, error) {
	f.arguments = arguments
	return "tool output", nil
}

func TestExecuteOmniToolUsesExposedSnapshot(t *testing.T) {
	fake := &omniFakeTool{name: "visible"}
	output, err := executeOmniTool(context.Background(), map[string]intent.InvokableTool{"visible": fake}, "visible", `{"value":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if output != "tool output" || fake.arguments != `{"value":1}` {
		t.Fatalf("工具输出 = %q，参数 = %q", output, fake.arguments)
	}
}

func TestExecuteOmniToolRejectsUnexposedName(t *testing.T) {
	_, err := executeOmniTool(context.Background(), map[string]intent.InvokableTool{}, "hidden", `{}`)
	if err == nil {
		t.Fatal("未曝光工具必须返回错误")
	}
}
