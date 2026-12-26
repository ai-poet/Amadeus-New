package screens

import (
	"errors"
	"testing"

	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

func TestSkinPickerStateMachine(t *testing.T) {
	var st SkinPickerState

	// Closing when closed is a no-op.
	if next, handled := st.ClosePanel(); handled || next.Open {
		t.Fatalf("closed ClosePanel = (%+v, %v), want unhandled", next, handled)
	}

	// Open -> Close when idle.
	st = st.OpenPanel()
	if !st.Open || st.Saving != "" {
		t.Fatalf("OpenPanel = %+v", st)
	}
	if next, handled := st.ClosePanel(); !handled || next.Open {
		t.Fatalf("idle ClosePanel = (%+v, %v), want closed", next, handled)
	}

	// Selecting already-active skin closes without triggering a switch.
	st = st.OpenPanel()
	next, shouldSwitch := st.BeginSelect(stage.SkinDefault, stage.SkinDefault)
	if shouldSwitch || next.Open || next.Saving != "" {
		t.Fatalf("same-skin BeginSelect = (%+v, %v), want close/no-switch", next, shouldSwitch)
	}

	// Selecting a different skin enters saving state and blocks close/re-entry.
	st = st.OpenPanel()
	st, shouldSwitch = st.BeginSelect(stage.SkinDefault, stage.SkinChristmas)
	if !shouldSwitch || !st.Open || st.Saving != stage.SkinChristmas {
		t.Fatalf("different-skin BeginSelect = (%+v, %v)", st, shouldSwitch)
	}
	if blocked, handled := st.ClosePanel(); !handled || !blocked.Open || blocked.Saving != stage.SkinChristmas {
		t.Fatalf("ClosePanel while saving should stay open and swallow event, got (%+v, %v)", blocked, handled)
	}
	if dup, dupSwitch := st.BeginSelect(stage.SkinDefault, stage.SkinDefault); dupSwitch || dup.Saving != stage.SkinChristmas {
		t.Fatalf("BeginSelect while saving should be ignored, got (%+v, %v)", dup, dupSwitch)
	}

	// Failure clears saving but keeps panel open so user sees toast & can retry.
	st = st.FinishSelect(errors.New("network error"))
	if !st.Open || st.Saving != "" {
		t.Fatalf("FinishSelect(err) = %+v, want Open=true Saving=''", st)
	}

	// Success clears saving and closes panel.
	st, shouldSwitch = st.BeginSelect(stage.SkinDefault, stage.SkinChristmas)
	if !shouldSwitch {
		t.Fatal("retry BeginSelect should trigger switch")
	}
	st = st.FinishSelect(nil)
	if st.Open || st.Saving != "" {
		t.Fatalf("FinishSelect(nil) = %+v, want closed", st)
	}
}
