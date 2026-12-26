package ui

import (
	"testing"

	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

type memKV struct {
	m map[string]string
}

func (k *memKV) GetString(key string) (string, bool) {
	v, ok := k.m[key]
	return v, ok
}

func (k *memKV) SetString(key, val string) {
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[key] = val
}

func TestReconcileAndPairSkinScenePersistence(t *testing.T) {
	kv := &memKV{}
	bus := stage.NewBus(kv)
	bus.Hydrate()
	base := stage.SceneState{Place: stage.SceneLounge, Time: stage.SceneNoon, Mode: stage.SceneModeAuto}
	bus.SetScene(base.Place, base.Time, base.Mode)

	// 1. 切入圣诞皮肤：持久化备份基础场景，再覆盖为 desk/night/manual。
	pairSceneForSkin(bus, kv, stage.SkinChristmas)
	if got := bus.Scene(); got != (stage.SceneState{Place: stage.SceneDesk, Time: stage.SceneNight, Mode: stage.SceneModeManual}) {
		t.Fatalf("after pairing christmas scene = %+v, want desk/night/manual", got)
	}
	backup, ok := loadSceneBackup(kv)
	if !ok || backup != base {
		t.Fatalf("backup = (%+v, %v), want (%+v, true)", backup, ok, base)
	}

	// 2. 模拟圣诞状态下重启：Hydrate 读出 desk/night/manual，reconcile 应保持圣诞场景与备份不变。
	bus2 := stage.NewBus(kv)
	bus2.Hydrate()
	reconcileSkinScene(bus2, kv, stage.SkinChristmas)
	if got := bus2.Scene(); got != (stage.SceneState{Place: stage.SceneDesk, Time: stage.SceneNight, Mode: stage.SceneModeManual}) {
		t.Fatalf("after restart in christmas scene = %+v, want desk/night/manual", got)
	}
	if _, ok := loadSceneBackup(kv); !ok {
		t.Fatal("backup must remain persisted while christmas skin is active")
	}

	// 3. 重启后切回默认皮肤：从 KV 恢复重启前的基础场景并清备份。
	pairSceneForSkin(bus2, kv, stage.SkinDefault)
	if got := bus2.Scene(); got != base {
		t.Fatalf("after restoring default scene = %+v, want %+v", got, base)
	}
	if _, ok := loadSceneBackup(kv); ok {
		t.Fatal("backup must be cleared after restoring default scene")
	}

	// 4. 异常残留恢复：默认皮肤启动但 KV 仍有备份 → reconcile 恢复基础场景并清除备份。
	saveSceneBackup(kv, base)
	bus3 := stage.NewBus(kv)
	bus3.SetScene(stage.SceneDesk, stage.SceneNight, stage.SceneModeManual)
	reconcileSkinScene(bus3, kv, stage.SkinDefault)
	if got := bus3.Scene(); got != base {
		t.Fatalf("reconcile default with stale backup = %+v, want %+v", got, base)
	}
	if _, ok := loadSceneBackup(kv); ok {
		t.Fatal("stale backup must be cleared on default reconcile")
	}

	// 5. 老版本圣诞用户升级（无备份）：reconcile 补存当前场景为备份，不破坏现场景。
	kvUpgrade := &memKV{}
	busUp := stage.NewBus(kvUpgrade)
	busUp.SetScene(stage.SceneDesk, stage.SceneNight, stage.SceneModeManual)
	reconcileSkinScene(busUp, kvUpgrade, stage.SkinChristmas)
	if _, ok := loadSceneBackup(kvUpgrade); !ok {
		t.Fatal("upgrade christmas user without backup should seed backup")
	}
}
