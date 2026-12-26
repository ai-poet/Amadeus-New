package stage

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
)

// Exact constants mirrored from amadeus-system/src/app/stage/StageEngine.ts.
const (
	DefaultMouthSmallThreshold = 0.08
	DefaultMouthOpenThreshold  = 0.30

	MouthMinIntervalMS   = 110
	MouthCloseHoldMS     = 150
	SingingMouthHoldMS   = 400
	SingingExpressionKey = "singing"

	BlinkMinMS    = 2600
	BlinkMaxMS    = 6200
	BlinkClosedMS = 110

	FadeExpressionMS = 150.0
	FadePoseMS       = 220.0

	PoseRotateMS      = 50_000
	MotionHoldMS      = 2_500
	PoseMinIntervalMS = 9_000
	PoseRetryMS       = 1_200

	HeightFillPortrait    = 1.00
	HeightFillLandscape   = 0.97
	MaxWidthFillPortrait  = 1.10
	MaxWidthFillLandscape = 1.45

	FaceClearancePx = 24.0
	MaxTopCropRatio = 0.08
	FacePivotYRatio = 650.0 / 1024.0

	SwayPeriodMS = 520.0
	SwayMaxRad   = 0.008
	SwayMaxX     = 2.0
	SwayDecayMS  = 300.0

	// BreathingIntervalMS 是仅呼吸微摆活跃时的建议帧间隔（约 20fps），用于降低空闲 CPU 占用。
	BreathingIntervalMS = 50.0
)

// EmotionPosePool maps each bare expression to its 3 layered poses in descending fit order (54 poses total).
var EmotionPosePool = map[string][]string{
	"eyes_closed":       {"pose-clasped-hands", "pose-relaxed-folded-arms", "pose-hand-on-heart"},
	"normal":            {"pose-folded-arms", "pose-explain", "pose-hand-on-hip"},
	"happy":             {"pose-clasped-hands", "pose-welcome", "pose-wave"},
	"sad":               {"pose-low-clasp", "pose-hold-opposite-arm", "pose-hand-on-heart"},
	"annoyed":           {"pose-folded-arms", "pose-dismissive-wave", "pose-hand-on-hip"},
	"blush":             {"pose-shy-clasp", "pose-fingertips-together", "pose-small-wave"},
	"disappointed":      {"pose-loose-folded-arms", "pose-low-clasp", "pose-hold-opposite-arm"},
	"indifferent":       {"pose-folded-arms", "pose-hand-on-hip", "pose-dismissive-wave"},
	"side":              {"pose-folded-arms", "pose-hand-on-hip", "pose-explain"},
	"sided_blush":       {"pose-shy-clasp", "pose-fingertips-together", "pose-small-wave"},
	"sided_eyes_closed": {"pose-clasped-hands", "pose-relaxed-folded-arms", "pose-hand-on-heart"},
	"sided_pleasant":    {"pose-clasped-hands", "pose-welcome", "pose-wave"},
	"sided_surprised":   {"pose-hand-on-chest", "pose-raised-palms", "pose-raised-hand"},
	"sided_thinking":    {"pose-hand-to-chin", "pose-support-elbow", "pose-questioning-palm"},
	"sided_worried":     {"pose-hand-on-heart", "pose-hold-opposite-arm", "pose-low-clasp"},
	"singing":           {},
	"winking":           {"pose-hand-on-hip", "pose-v-sign", "pose-wave"},
}

var allEntryExpressions = []string{
	"eyes_closed", "normal", "sided_eyes_closed", "sided_pleasant", "indifferent", "side",
}

// EntryExpressions returns the currently allowed entry expressions respecting ClosedEyesEnabled.
func EntryExpressions() []string {
	out := make([]string, 0, len(allEntryExpressions))
	for _, expr := range allEntryExpressions {
		if !IsClosedEyesExpression(expr) {
			out = append(out, expr)
		}
	}
	return out
}

// PosePoolFor resolves the pose pool for an expression, stripping skin prefixes
// such as "xmas_" ("xmas_sided_eyes_closed" -> "sided_eyes_closed").
func PosePoolFor(expression string) []string {
	name := expression
	for name != "" {
		if direct, ok := EmotionPosePool[name]; ok {
			return direct
		}
		cut := strings.IndexByte(name, '_')
		if cut <= 0 {
			break
		}
		name = name[cut+1:]
	}
	return nil
}

// Global texture ref-count & lastEntryLook matching StageEngine.ts module state.
var (
	globalStageMu   sync.Mutex
	lastEntryLook   string
	globalTexRefs   = map[string]int{}
)

// ResetEntryMemory clears lastEntryLook (intended for deterministic unit tests).
func ResetEntryMemory() {
	globalStageMu.Lock()
	lastEntryLook = ""
	globalStageMu.Unlock()
}

// TextureRefCount reports the global refcount for a texture path (used by tests and caches).
func TextureRefCount(path string) int {
	globalStageMu.Lock()
	defer globalStageMu.Unlock()
	return globalTexRefs[path]
}

// ResetTextureRefs resets all global texture refcounts (for tests).
func ResetTextureRefs() {
	globalStageMu.Lock()
	clear(globalTexRefs)
	globalStageMu.Unlock()
}

// TextureLoader abstracts texture loading/unloading for headless testing and NSGo rendering.
type TextureLoader interface {
	Load(path string) error
	Unload(path string)
}

type noopTextureLoader struct{}

func (noopTextureLoader) Load(string) error { return nil }
func (noopTextureLoader) Unload(string)     {}

// MouthThresholds configures closed/small/open thresholds.
type MouthThresholds struct {
	Small float64
	Open  float64
}

// EngineOptions configures a StageEngine instance.
type EngineOptions struct {
	BaseURL         string
	Manifest        *SpriteManifest
	DefaultManifest *SpriteManifest
	DefaultBaseURL  string
	MouthThresholds *MouthThresholds
	BottomInset     float64
	Random          func() float64
	Now             func() time.Time
	Loader          TextureLoader
	DisableTimers   bool
}

type poseReason string

const (
	poseReasonEmotionChange poseReason = "emotion-change"
	poseReasonRotate        poseReason = "rotate"
	poseReasonEntry         poseReason = "entry"
)

type fadeGroup struct {
	p      float64
	dur    float64
	layers []*FadeLayer
}

// FrameLayerSnapshot is a single draw command inside FrameSnapshot.
type FrameLayerSnapshot struct {
	Name      string
	Visible   bool
	Transform LayerTransform
	BackPath  string
	BackVis   bool
	BackAlpha float64
	BackOff   Vec2
	FrontPath string
	FrontAlp  float64
}

// FrameSnapshot is a complete read-only render snapshot emitted by Engine.Snapshot().
// Both core.Canvas and gpu.View renderers consume this without touching Engine internals.
type FrameSnapshot struct {
	ViewportW float64
	ViewportH float64
	CanvasW   float64
	CanvasH   float64
	PackWidth float64
	Root      LayerTransform
	Underlay  FrameLayerSnapshot
	Body      FrameLayerSnapshot
	Face      LayerTransform
	Head      FrameLayerSnapshot
	Mouth     FrameLayerSnapshot
	Singing   bool
	Animating bool
}

// Engine is the pure-Go port of StageEngine.ts.
type Engine struct {
	mu sync.Mutex

	manifest        *SpriteManifest
	baseURL         string
	defaultManifest *SpriteManifest
	defaultBaseURL  string
	thresholds      MouthThresholds
	bottomInset     float64
	viewportW       float64
	viewportH       float64

	unit  float64
	root  LayerTransform
	baseX float64

	underlay *FadeLayer
	body     *FadeLayer
	face     LayerTransform
	head     *FadeLayer
	mouth    *FadeLayer

	expression string
	pose       string
	eye        EyeState
	mouthState MouthState

	breathing     bool
	autoBlink     bool
	reducedMotion bool

	nowFn         func() time.Time
	defaultRandom func() float64
	random        func() float64
	loader        TextureLoader
	disableTimers bool

	mouthHoldUntil   time.Time
	mouthNextChange  time.Time
	motionHoldUntil  time.Time
	poseNextChangeAt time.Time
	elapsedMS        float64
	swayEnergy       float64

	poseCursor       map[string]int
	lastEmotionPick  map[string]string
	forcedExpression string

	fade          *fadeGroup
	mouthOffset   Vec2
	mouthFadeBack *Vec2

	version        uint64
	mouthVersion   uint64
	eyeVersion     uint64
	frameCount     uint64
	pendingPoseEye bool

	loaded         map[string]struct{}
	inFlight       map[string]int
	pendingDestroy map[string]struct{}
	destroyed      bool

	blinkTimer    *time.Timer
	idlePoseTimer *time.Timer

	nextDirtyID    int
	dirtyListeners map[int]func()
	onDirty        func()
}

// NewEngine creates a new StageEngine instance. Call Mount(vw, vh) to initialize entry look and layout.
func NewEngine(opts EngineOptions) *Engine {
	m := opts.Manifest
	if m == nil {
		m = normalizeRawManifest(&rawManifest{}, opts.BaseURL)
	}
	defM := opts.DefaultManifest
	if defM == nil {
		defM = m
	}
	baseURL := strings.TrimRight(opts.BaseURL, "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(m.BaseURL, "/")
	}
	defBaseURL := strings.TrimRight(opts.DefaultBaseURL, "/")
	if defBaseURL == "" {
		defBaseURL = strings.TrimRight(defM.BaseURL, "/")
		if defBaseURL == "" {
			defBaseURL = baseURL
		}
	}
	th := MouthThresholds{Small: DefaultMouthSmallThreshold, Open: DefaultMouthOpenThreshold}
	if opts.MouthThresholds != nil {
		th = *opts.MouthThresholds
	}
	rnd := opts.Random
	if rnd == nil {
		rnd = rand.Float64
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	loader := opts.Loader
	if loader == nil {
		loader = noopTextureLoader{}
	}

	unit := 1.0
	if m.PackWidth > 0 && m.Canvas.Width > 0 {
		unit = m.Canvas.Width / m.PackWidth
	}

	e := &Engine{
		manifest:        m,
		baseURL:         baseURL,
		defaultManifest: defM,
		defaultBaseURL:  defBaseURL,
		thresholds:      th,
		bottomInset:     opts.BottomInset,
		unit:            unit,
		root:            defaultTransform(),
		underlay:        NewFadeLayer(),
		body:            NewFadeLayer(),
		face:            defaultTransform(),
		head:            NewFadeLayer(),
		mouth:           NewFadeLayer(),
		expression:      ResolveExpressionName("eyes_closed"),
		eye:             EyeOpen,
		mouthState:      MouthClosed,
		breathing:       true,
		autoBlink:       true,
		nowFn:           nowFn,
		defaultRandom:   rnd,
		random:          rnd,
		loader:          loader,
		disableTimers:   opts.DisableTimers,
		poseCursor:      map[string]int{},
		lastEmotionPick: map[string]string{},
		loaded:          map[string]struct{}{},
		inFlight:        map[string]int{},
		pendingDestroy:  map[string]struct{}{},
		dirtyListeners:  map[int]func(){},
	}
	e.underlay.Transform.ScaleX, e.underlay.Transform.ScaleY = unit, unit
	e.body.Transform.ScaleX, e.body.Transform.ScaleY = unit, unit
	e.face.ScaleX, e.face.ScaleY = unit, unit
	return e
}

// SetOnDirty registers the primary dirty callback invoked whenever state/textures change.
func (e *Engine) SetOnDirty(fn func()) {
	e.mu.Lock()
	e.onDirty = fn
	e.mu.Unlock()
}

// AddOnDirty registers an additional dirty listener and returns an unsubscribe func.
// Multiple CanvasViews observing the same Engine can attach/detach without clobbering each other.
func (e *Engine) AddOnDirty(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	e.mu.Lock()
	e.nextDirtyID++
	id := e.nextDirtyID
	if e.dirtyListeners == nil {
		e.dirtyListeners = map[int]func(){}
	}
	e.dirtyListeners[id] = fn
	e.mu.Unlock()
	return func() {
		e.mu.Lock()
		delete(e.dirtyListeners, id)
		e.mu.Unlock()
	}
}

func (e *Engine) notifyDirty() {
	e.mu.Lock()
	primary := e.onDirty
	var listeners []func()
	if len(e.dirtyListeners) > 0 {
		listeners = make([]func(), 0, len(e.dirtyListeners))
		for _, fn := range e.dirtyListeners {
			listeners = append(listeners, fn)
		}
	}
	e.mu.Unlock()
	if primary != nil {
		primary()
	}
	for _, fn := range listeners {
		fn()
	}
}

func (e *Engine) CurrentExpression() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.expression
}

func (e *Engine) CurrentPose() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pose
}

func (e *Engine) CurrentEye() EyeState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.eye
}

func (e *Engine) CurrentMouth() MouthState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mouthState
}

func isSingingExpr(expr string) bool {
	return expr == SingingExpressionKey || strings.HasSuffix(expr, "_"+SingingExpressionKey)
}

func (e *Engine) IsSinging() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return isSingingExpr(e.expression)
}

// GetEmotionMap exports the effective emotionMap (skin overrides default).
func (e *Engine) GetEmotionMap() map[Emotion][]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	merged := map[Emotion][]string{}
	for emo, list := range e.defaultManifest.EmotionMap {
		if len(list) > 0 {
			cp := make([]string, len(list))
			copy(cp, list)
			merged[emo] = cp
		}
	}
	if e.manifest != e.defaultManifest {
		for emo, list := range e.manifest.EmotionMap {
			if len(list) > 0 {
				cp := make([]string, len(list))
				copy(cp, list)
				merged[emo] = cp
			}
		}
	}
	return merged
}

// SetRandomSeed fixes a deterministic PRNG (nil restores default).
func (e *Engine) SetRandomSeed(seed *uint32) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if seed == nil {
		e.random = e.defaultRandom
		return
	}
	e.random = mulberry32(*seed)
}

// SetForcedExpression locks emotion resolution to one expression (empty clears).
func (e *Engine) SetForcedExpression(expr string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.forcedExpression = strings.TrimSpace(expr)
}

// Mount initializes the engine for a viewport of size (vw, vh), picks an entry
// look, loads its textures, lays out the character, and starts blink/idle timers.
func (e *Engine) Mount(vw, vh float64) error {
	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return nil
	}
	e.viewportW = vw
	e.viewportH = vh
	if e.manifest.PackWidth > 0 && e.manifest.Canvas.Width > 0 {
		e.unit = e.manifest.Canvas.Width / e.manifest.PackWidth
	}
	e.underlay.Transform.ScaleX, e.underlay.Transform.ScaleY = e.unit, e.unit
	e.body.Transform.ScaleX, e.body.Transform.ScaleY = e.unit, e.unit
	e.face.ScaleX, e.face.ScaleY = e.unit, e.unit
	entryExpr, entryPose := e.pickEntryLookLocked()
	e.mu.Unlock()

	if err := e.SetExpression(entryExpr, entryPose, true); err != nil {
		return err
	}

	e.mu.Lock()
	e.layoutLocked()
	e.scheduleBlinkLocked()
	e.scheduleIdlePoseLocked(800*time.Millisecond, poseReasonEntry)
	e.mu.Unlock()
	e.notifyDirty()
	return nil
}

// Resize updates viewport dimensions and recomputes layout.
func (e *Engine) Resize(vw, vh float64) {
	e.mu.Lock()
	if vw == e.viewportW && vh == e.viewportH {
		e.mu.Unlock()
		return
	}
	e.viewportW = vw
	e.viewportH = vh
	e.layoutLocked()
	e.mu.Unlock()
	e.notifyDirty()
}

// SetBottomInset updates the face clearance line height and re-runs layout.
func (e *Engine) SetBottomInset(px float64) {
	e.mu.Lock()
	e.bottomInset = px
	e.layoutLocked()
	e.mu.Unlock()
	e.notifyDirty()
}

func (e *Engine) layoutLocked() {
	vw, vh := e.viewportW, e.viewportH
	if vw <= 0 || vh <= 0 {
		return
	}
	cw, ch := e.manifest.Canvas.Width, e.manifest.Canvas.Height
	c := e.manifest.Content
	if cw <= 0 || ch <= 0 || c.HeightRatio <= 0 || c.WidthRatio <= 0 {
		return
	}
	landscape := vw >= vh
	hFill := HeightFillPortrait
	wFill := MaxWidthFillPortrait
	if landscape {
		hFill = HeightFillLandscape
		wFill = MaxWidthFillLandscape
	}

	heightScale := (vh * hFill) / (ch * c.HeightRatio)
	widthScale := (vw * wFill) / (cw * c.WidthRatio)
	scale := math.Min(heightScale, widthScale)
	y := vh - ch*scale*c.BottomYRatio

	denom := ch * (1 - c.MouthYRatio)
	if denom > 0 {
		minScale := (e.bottomInset + FaceClearancePx) / denom
		if scale < minScale {
			grown := math.Min(minScale, scale*(1+(MaxTopCropRatio*vh)/(ch*scale)))
			scale = grown
			if grown >= minScale {
				y = vh - ch*scale*c.BottomYRatio
			} else {
				y = vh - e.bottomInset - FaceClearancePx - ch*scale*c.MouthYRatio
			}
		}
	}

	e.root.ScaleX = scale
	e.root.ScaleY = scale
	e.root.X = vw/2 - cw*scale*c.CenterXRatio
	e.baseX = e.root.X
	e.root.Y = y
}

type exprSource struct {
	manifest *SpriteManifest
	baseURL  string
	entry    ExpressionEntry
}

func (e *Engine) expressionSourceLocked(name string) *exprSource {
	target := ResolveExpressionName(name)
	if entry, ok := e.manifest.Expressions[target]; ok {
		return &exprSource{manifest: e.manifest, baseURL: e.baseURL, entry: entry}
	}
	if e.defaultManifest != e.manifest {
		if entry, ok := e.defaultManifest.Expressions[target]; ok {
			return &exprSource{manifest: e.defaultManifest, baseURL: e.defaultBaseURL, entry: entry}
		}
	}
	return nil
}

func (e *Engine) fallbackExpressionLocked(preferDefault bool) string {
	var candidates []string
	if preferDefault {
		candidates = []string{e.defaultManifest.Fallback.Expression, e.manifest.Fallback.Expression}
	} else {
		candidates = []string{e.manifest.Fallback.Expression, e.defaultManifest.Fallback.Expression}
	}
	for _, raw := range candidates {
		if raw == "" {
			continue
		}
		target := ResolveExpressionName(raw)
		if e.expressionSourceLocked(target) != nil {
			return target
		}
	}
	return ""
}

func spriteURL(baseURL, expression, file string) string {
	return fmt.Sprintf("%s/sprites/%s/%s", strings.TrimRight(baseURL, "/"), expression, file)
}

func (e *Engine) acquireTextureLocked(path string) {
	if path == "" || e.destroyed {
		return
	}
	if _, ok := e.loaded[path]; !ok {
		e.loaded[path] = struct{}{}
		globalStageMu.Lock()
		globalTexRefs[path]++
		globalStageMu.Unlock()
	}
}

func releaseGlobalTexture(path string, loader TextureLoader) {
	if path == "" {
		return
	}
	unload := false
	globalStageMu.Lock()
	left := globalTexRefs[path] - 1
	if left > 0 {
		globalTexRefs[path] = left
	} else {
		delete(globalTexRefs, path)
		unload = true
	}
	globalStageMu.Unlock()
	if unload && loader != nil {
		loader.Unload(path)
	}
}

func (e *Engine) loadTexture(path string) error {
	if path == "" {
		return nil
	}
	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return nil
	}
	e.acquireTextureLocked(path)
	e.inFlight[path]++
	loader := e.loader
	e.mu.Unlock()

	err := loader.Load(path)

	releaseAfterDestroy := false
	e.mu.Lock()
	e.inFlight[path]--
	if e.inFlight[path] <= 0 {
		delete(e.inFlight, path)
		if e.destroyed {
			if _, pending := e.pendingDestroy[path]; pending {
				delete(e.pendingDestroy, path)
				releaseAfterDestroy = true
			}
		}
	}
	e.mu.Unlock()

	if releaseAfterDestroy {
		releaseGlobalTexture(path, loader)
	}
	return err
}

func (e *Engine) headFadingLocked() bool {
	return e.head.IsFading() || (e.fade != nil && containsLayer(e.fade.layers, e.head))
}

type layerWrite struct {
	layer *FadeLayer
	path  string
}

func (e *Engine) swapGroupLocked(writes []layerWrite, durMS float64) {
	e.commitFadeLocked()
	// 新切换组作废旧淡出阶段遗留的待应用 pose 闭眼补丁。
	e.pendingPoseEye = false
	var faded []*FadeLayer
	for _, w := range writes {
		if durMS > 0 && w.layer.FadeTo(w.path) {
			faded = append(faded, w.layer)
		} else {
			w.layer.SetTextureNow(w.path)
		}
	}
	if len(faded) == 0 {
		return
	}
	e.fade = &fadeGroup{p: 0, dur: durMS, layers: faded}
	for _, l := range faded {
		l.ApplyFade(0)
	}
}

func (e *Engine) commitFadeLocked() {
	if e.fade == nil {
		return
	}
	for _, l := range e.fade.layers {
		l.Commit()
	}
	if e.pose != "" {
		if e.head.FrontPath == "" {
			e.head.Visible = false
		}
		if e.mouth.FrontPath == "" {
			e.mouth.Visible = false
		}
		// pose 淡入稳定后若仍处于闭眼状态且该 pose 拥有闭眼补丁，登记在解锁后补应用。
		if ClosedEyesEnabled && e.eye == EyeClosed && !e.head.Visible {
			if src := e.expressionSourceLocked(e.expression); src != nil {
				if pose, ok := src.entry.Poses[e.pose]; ok && pose.Files.EyesClosed != "" {
					e.pendingPoseEye = true
				}
			}
		}
	}
	e.fade = nil
	e.mouthFadeBack = nil
}

func (e *Engine) tickFadeLocked(deltaMS float64) {
	f := e.fade
	if f == nil {
		return
	}
	f.p = math.Min(1, f.p+deltaMS/f.dur)
	if f.p >= 1 {
		e.commitFadeLocked()
		return
	}
	for _, l := range f.layers {
		l.ApplyFade(f.p)
	}
}

func (e *Engine) resolveEmotionCandidatesLocked(emotion Emotion) []string {
	filterIn := func(raw []string, exprs map[string]ExpressionEntry) []string {
		seen := map[string]struct{}{}
		var out []string
		for _, name := range raw {
			r := ResolveExpressionName(name)
			if _, ok := exprs[r]; !ok {
				continue
			}
			if _, dup := seen[r]; !dup {
				seen[r] = struct{}{}
				out = append(out, r)
			}
		}
		return out
	}

	if primary := filterIn(e.manifest.EmotionMap[emotion], e.manifest.Expressions); len(primary) > 0 {
		return primary
	}
	if e.defaultManifest != e.manifest {
		if fb := filterIn(e.defaultManifest.EmotionMap[emotion], e.defaultManifest.Expressions); len(fb) > 0 {
			return fb
		}
	}
	if IsClosedEyesExpression(string(emotion)) {
		r := ResolveExpressionName(string(emotion))
		if e.expressionSourceLocked(r) != nil {
			return []string{r}
		}
	}
	if fb := e.fallbackExpressionLocked(false); fb != "" {
		return []string{fb}
	}
	return nil
}

func (e *Engine) pickEmotionCandidateLocked(emotion Emotion, candidates []string) string {
	if len(candidates) == 1 {
		e.lastEmotionPick[string(emotion)] = candidates[0]
		return candidates[0]
	}
	avoid := map[string]struct{}{e.expression: {}}
	if last, ok := e.lastEmotionPick[string(emotion)]; ok && last != "" {
		avoid[last] = struct{}{}
	}
	var pool []string
	for _, c := range candidates {
		if _, skip := avoid[c]; !skip {
			pool = append(pool, c)
		}
	}
	if len(pool) == 0 {
		for _, c := range candidates {
			if c != e.expression {
				pool = append(pool, c)
			}
		}
	}
	if len(pool) == 0 {
		pool = candidates
	}
	idx := int(math.Floor(e.random() * float64(len(pool))))
	if idx < 0 {
		idx = 0
	} else if idx >= len(pool) {
		idx = len(pool) - 1
	}
	picked := pool[idx]
	e.lastEmotionPick[string(emotion)] = picked
	return picked
}

// PreviewEmotion immediately displays the primary expression for emotion without
// idle-pose/motion-hold throttling (intended for StageSettings interactive preview).
func (e *Engine) PreviewEmotion(emotion Emotion) error {
	e.mu.Lock()
	candidates := e.resolveEmotionCandidatesLocked(emotion)
	e.mu.Unlock()
	if len(candidates) == 0 {
		return nil
	}
	return e.SetExpression(candidates[0], "", true)
}

// ApplyEmotion applies one of the 21 server emotions, respecting motion hold and pose throttle.
func (e *Engine) ApplyEmotion(emotion Emotion) error {
	e.mu.Lock()
	var candidates []string
	if e.forcedExpression != "" && e.expressionSourceLocked(e.forcedExpression) != nil {
		candidates = []string{ResolveExpressionName(e.forcedExpression)}
	} else {
		candidates = e.resolveEmotionCandidatesLocked(emotion)
	}
	if len(candidates) == 0 {
		e.mu.Unlock()
		return nil
	}

	now := e.nowFn()
	inCandidates := false
	for _, c := range candidates {
		if c == e.expression {
			inCandidates = true
			break
		}
	}

	var target string
	if inCandidates {
		if e.pose == "" {
			e.mu.Unlock()
			return nil
		}
		if now.Before(e.motionHoldUntil) {
			e.mu.Unlock()
			return nil
		}
		target = e.expression
	} else {
		target = e.pickEmotionCandidateLocked(emotion, candidates)
	}

	keepPose := e.pose != "" && now.Before(e.poseNextChangeAt)
	currentPose := e.pose
	e.mu.Unlock()

	if keepPose {
		return e.setExpressionKeepingPose(target, currentPose)
	}
	if err := e.SetExpression(target, "", true); err != nil {
		return err
	}
	e.mu.Lock()
	e.scheduleIdlePoseLocked(800*time.Millisecond, poseReasonEmotionChange)
	e.mu.Unlock()
	return nil
}

func (e *Engine) setExpressionKeepingPose(name, keep string) error {
	target := ResolveExpressionName(name)
	e.mu.Lock()
	src := e.expressionSourceLocked(target)
	hasPose := keep != "" && src != nil
	if hasPose {
		_, hasPose = src.entry.Poses[keep]
	}
	e.mu.Unlock()

	if hasPose {
		return e.ApplyPose(target, keep)
	}
	if err := e.SetExpression(target, "", true); err != nil {
		return err
	}
	e.mu.Lock()
	e.scheduleIdlePoseLocked(800*time.Millisecond, poseReasonEmotionChange)
	e.mu.Unlock()
	return nil
}

// SetExpression switches to the rig form of an expression with 150ms crossfade.
func (e *Engine) SetExpression(name string, prefetchPose string, allowFallback bool) error {
	target := ResolveExpressionName(name)

	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return nil
	}
	src := e.expressionSourceLocked(target)
	if src == nil {
		fb := ""
		if allowFallback {
			fb = e.fallbackExpressionLocked(false)
		}
		e.mu.Unlock()
		if fb != "" && fb != target {
			return e.SetExpression(fb, "", false)
		}
		return nil
	}
	e.version++
	token := e.version
	eye := e.eye
	if !ClosedEyesEnabled {
		eye = EyeOpen
	}
	mouthState := e.mouthState
	supportsBlink := EffectiveSupportsBlink(src.entry.SupportsBlink)

	var underlayPath string
	if src.entry.Underlay != "" {
		underlayPath = spriteURL(src.baseURL, target, src.entry.Underlay)
	}
	bodyPath := spriteURL(src.baseURL, target, src.entry.Rig.Body)
	headFile := src.entry.Rig.HeadOpen
	if eye == EyeClosed && supportsBlink {
		headFile = src.entry.Rig.HeadClosed
	}
	headPath := spriteURL(src.baseURL, target, headFile)
	mouthPath := spriteURL(src.baseURL, target, rigMouthFile(src.entry.Rig, mouthState))
	preferDefault := src.manifest == e.manifest && e.defaultManifest != e.manifest
	e.mu.Unlock()

	var loadErr error
	for _, p := range []string{underlayPath, bodyPath, headPath, mouthPath} {
		if p == "" {
			continue
		}
		if err := e.loadTexture(p); err != nil {
			loadErr = err
			break
		}
	}
	if loadErr != nil {
		e.mu.Lock()
		stale := e.destroyed || token != e.version
		fb := ""
		if !stale && allowFallback {
			fb = e.fallbackExpressionLocked(preferDefault)
		}
		e.mu.Unlock()
		if !stale && fb != "" && fb != target {
			return e.SetExpression(fb, "", false)
		}
		return loadErr
	}

	e.mu.Lock()
	if e.destroyed || token != e.version {
		e.mu.Unlock()
		return nil
	}

	e.expression = target
	e.pose = ""
	if !ClosedEyesEnabled {
		e.eye = EyeOpen
	}
	e.mouthVersion++
	e.eyeVersion++

	mouthDrifted := e.mouthState != mouthState
	prevMouthOffset := e.mouthOffset
	writes := []layerWrite{
		{e.underlay, underlayPath},
		{e.body, bodyPath},
		{e.head, headPath},
	}
	if !mouthDrifted {
		writes = append(writes, layerWrite{e.mouth, mouthPath})
	}
	e.swapGroupLocked(writes, FadeExpressionMS)
	if e.fade != nil && containsLayer(e.fade.layers, e.mouth) {
		cp := prevMouthOffset
		e.mouthFadeBack = &cp
	} else {
		e.mouthFadeBack = nil
	}
	e.head.Visible = true
	e.mouth.Visible = !mouthDrifted
	e.scalePartsLocked()

	needEyeFix := e.eye != eye && supportsBlink
	eyeToken := e.eyeVersion
	var fixHeadPath string
	if needEyeFix {
		hf := src.entry.Rig.HeadOpen
		if e.eye == EyeClosed {
			hf = src.entry.Rig.HeadClosed
		}
		fixHeadPath = spriteURL(src.baseURL, target, hf)
	}
	e.mu.Unlock()

	if mouthDrifted {
		_ = e.refreshMouth()
	}
	if needEyeFix && fixHeadPath != "" {
		if err := e.loadTexture(fixHeadPath); err == nil {
			e.mu.Lock()
			if !e.destroyed && eyeToken == e.eyeVersion && token == e.version {
				e.head.SetTextureNow(fixHeadPath)
			}
			e.mu.Unlock()
		}
	}
	e.prefetchIdlePose(target, prefetchPose)
	e.notifyDirty()
	return nil
}

func (e *Engine) prefetchIdlePose(expression, poseHint string) {
	target := ResolveExpressionName(expression)
	e.mu.Lock()
	poseID := poseHint
	if poseID == "" {
		if pool := e.posePoolLocked(target); len(pool) > 0 {
			poseID = pool[0]
		}
	}
	if poseID == "" {
		e.mu.Unlock()
		return
	}
	src := e.expressionSourceLocked(target)
	if src == nil {
		e.mu.Unlock()
		return
	}
	pose, ok := src.entry.Poses[poseID]
	if !ok || pose.Files.Full == "" {
		e.mu.Unlock()
		return
	}
	p := spriteURL(src.baseURL, target, pose.Files.Full)
	e.mu.Unlock()
	_ = e.loadTexture(p)
}

// PlayMotion executes one of the 22 firmware / stage motion actions.
func (e *Engine) PlayMotion(action string) string {
	if e.IsSinging() {
		return "唱歌中，保持 singing 立绘"
	}
	if !IsMotionAction(action) {
		return fmt.Sprintf("未知动作: %s", action)
	}

	e.mu.Lock()
	spec, ok := e.manifest.MotionMap[action]
	if !ok && e.defaultManifest != e.manifest {
		spec, ok = e.defaultManifest.MotionMap[action]
	}
	e.mu.Unlock()
	if !ok {
		return fmt.Sprintf("动作 %s 未配置", action)
	}

	expression := ResolveExpressionName(spec.Expression)
	_ = e.SetExpression(expression, "", true)
	if spec.Pose == nil || *spec.Pose == "" {
		return fmt.Sprintf("已切换到 %s", expression)
	}

	poseID := *spec.Pose
	e.mu.Lock()
	src := e.expressionSourceLocked(expression)
	hasPose := src != nil
	if hasPose {
		_, hasPose = src.entry.Poses[poseID]
	}
	e.mu.Unlock()
	if !hasPose {
		return fmt.Sprintf("已切换到 %s（该表情下没有 %s 姿势）", expression, poseID)
	}

	_ = e.ApplyPose(expression, poseID)
	return fmt.Sprintf("已执行 %s：%s + %s，可同步口型", action, expression, poseID)
}

// ApplyPose transitions to a full layered pose sprite with 220ms crossfade.
func (e *Engine) ApplyPose(expression, poseID string) error {
	target := ResolveExpressionName(expression)
	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return nil
	}
	src := e.expressionSourceLocked(target)
	if src == nil {
		e.mu.Unlock()
		return nil
	}
	pose, ok := src.entry.Poses[poseID]
	if !ok || pose.Files.Full == "" {
		e.mu.Unlock()
		return nil
	}
	e.version++
	token := e.version
	fullPath := spriteURL(src.baseURL, target, pose.Files.Full)
	eyesClosedFile := pose.Files.EyesClosed
	baseURL := src.baseURL
	e.mu.Unlock()

	if err := e.loadTexture(fullPath); err != nil {
		return err
	}

	e.mu.Lock()
	if e.destroyed || token != e.version {
		e.mu.Unlock()
		return nil
	}
	now := e.nowFn()
	wasPosed := e.pose != ""
	e.expression = target
	e.pose = poseID
	if !ClosedEyesEnabled {
		e.eye = EyeOpen
	}
	e.motionHoldUntil = now.Add(MotionHoldMS * time.Millisecond)
	e.poseNextChangeAt = now.Add(PoseMinIntervalMS * time.Millisecond)
	e.mouthVersion++
	e.eyeVersion++

	writes := []layerWrite{
		{e.body, fullPath},
		{e.underlay, ""},
	}
	if !wasPosed {
		if e.head.Visible && e.head.FrontPath != "" {
			writes = append(writes, layerWrite{e.head, ""})
		}
		if e.mouth.Visible && e.mouth.FrontPath != "" {
			writes = append(writes, layerWrite{e.mouth, ""})
		}
	}
	e.swapGroupLocked(writes, FadePoseMS)
	if e.fade == nil || !containsLayer(e.fade.layers, e.head) {
		e.head.Visible = false
	}
	if e.fade == nil || !containsLayer(e.fade.layers, e.mouth) {
		e.mouth.Visible = false
	}
	e.scalePartsLocked()

	needClosedEyes := ClosedEyesEnabled && e.eye == EyeClosed && eyesClosedFile != ""
	deferClosedEyes := needClosedEyes && e.headFadingLocked()
	if deferClosedEyes {
		// Rig->Pose 淡入期间 head 正承载淡出中的整头 back 层，推迟到 fade 完成时再贴闭眼补丁。
		e.pendingPoseEye = true
	}
	eyeToken := e.eyeVersion
	e.mu.Unlock()

	if needClosedEyes && !deferClosedEyes {
		eyePath := spriteURL(baseURL, target, eyesClosedFile)
		_ = e.applyPoseEyes(token, eyeToken, eyePath)
	}
	_ = e.syncPoseMouth(token)
	e.notifyDirty()
	return nil
}

// applyPoseEyes 加载并在校验形态/眼态代际且 head 不再淡出后应用 pose 闭眼补丁。
func (e *Engine) applyPoseEyes(formToken, eyeToken uint64, eyePath string) error {
	if eyePath == "" {
		return nil
	}
	if err := e.loadTexture(eyePath); err != nil {
		return err
	}
	e.mu.Lock()
	applied := false
	if !e.destroyed && formToken == e.version && eyeToken == e.eyeVersion &&
		e.pose != "" && ClosedEyesEnabled && e.eye == EyeClosed && !e.headFadingLocked() {
		e.head.Commit()
		e.head.SetTextureNow(eyePath)
		e.head.Visible = true
		applied = true
	}
	e.mu.Unlock()
	if applied {
		e.notifyDirty()
	}
	return nil
}

// applyPendingPoseEyes 在 fade 结束解锁后补应用被推迟的 pose 闭眼补丁。
func (e *Engine) applyPendingPoseEyes() {
	e.mu.Lock()
	if e.destroyed || !e.pendingPoseEye || e.pose == "" || !ClosedEyesEnabled || e.eye != EyeClosed || e.headFadingLocked() {
		if e.destroyed || e.pose == "" || !ClosedEyesEnabled || e.eye != EyeClosed {
			e.pendingPoseEye = false
		}
		e.mu.Unlock()
		return
	}
	src := e.expressionSourceLocked(e.expression)
	if src == nil {
		e.pendingPoseEye = false
		e.mu.Unlock()
		return
	}
	pose, ok := src.entry.Poses[e.pose]
	if !ok || pose.Files.EyesClosed == "" {
		e.pendingPoseEye = false
		e.mu.Unlock()
		return
	}
	formToken := e.version
	eyeToken := e.eyeVersion
	eyePath := spriteURL(src.baseURL, e.expression, pose.Files.EyesClosed)
	e.pendingPoseEye = false
	e.mu.Unlock()

	_ = e.applyPoseEyes(formToken, eyeToken, eyePath)
}

func (e *Engine) syncPoseMouth(formToken uint64) error {
	e.mu.Lock()
	if e.destroyed || e.pose == "" {
		e.mu.Unlock()
		return nil
	}
	src := e.expressionSourceLocked(e.expression)
	if src == nil {
		e.mu.Unlock()
		return nil
	}
	pose, ok := src.entry.Poses[e.pose]
	if !ok {
		e.mu.Unlock()
		return nil
	}
	var file string
	switch e.mouthState {
	case MouthOpen:
		file = pose.Files.MouthOpen
	case MouthSmall:
		file = pose.Files.MouthSmall
	}
	e.mouthVersion++
	token := e.mouthVersion
	if file == "" {
		if !e.mouth.IsFading() {
			e.mouth.Visible = false
		}
		e.positionMouthLocked()
		e.mu.Unlock()
		e.notifyDirty()
		return nil
	}
	mouthPath := spriteURL(src.baseURL, e.expression, file)
	e.mu.Unlock()

	if err := e.loadTexture(mouthPath); err != nil {
		return err
	}
	e.mu.Lock()
	if e.destroyed || token != e.mouthVersion || formToken != e.version {
		e.mu.Unlock()
		return nil
	}
	e.mouth.Commit()
	e.mouth.SetTextureNow(mouthPath)
	e.mouth.Visible = true
	e.positionMouthLocked()
	e.mu.Unlock()
	e.notifyDirty()
	return nil
}

func (e *Engine) positionMouthLocked() {
	src := e.expressionSourceLocked(e.expression)
	m := e.manifest
	if src != nil && src.manifest != e.manifest {
		m = src.manifest
	}
	off := MouthOffsetFor(m, e.expression, e.mouthState, e.pose)
	e.mouth.Transform.X = off.X
	e.mouth.Transform.Y = off.Y
	if e.fade != nil && containsLayer(e.fade.layers, e.mouth) && e.mouthFadeBack != nil {
		e.mouth.BackOffset = Vec2{
			X: e.mouthFadeBack.X - off.X,
			Y: e.mouthFadeBack.Y - off.Y,
		}
	} else {
		e.mouth.BackOffset = Vec2{}
		e.mouthFadeBack = nil
	}
	e.mouthOffset = off
}

func (e *Engine) scalePartsLocked() {
	posed := e.pose != ""
	cw, ch := e.manifest.Canvas.Width, e.manifest.Canvas.Height
	bottomPx := ch * e.manifest.Content.BottomYRatio

	anchorX, anchorY := 0.0, 0.0
	if posed {
		anchorX = cw / 2
		anchorY = bottomPx
	}
	for _, s := range []*FadeLayer{e.underlay, e.body} {
		s.Transform.PivotX = anchorX / e.unit
		s.Transform.PivotY = anchorY / e.unit
		s.Transform.X = anchorX
		s.Transform.Y = anchorY
	}
	faceY := ch * FacePivotYRatio
	if posed {
		faceY = bottomPx
	}
	e.face.PivotX = (cw / 2) / e.unit
	e.face.PivotY = faceY / e.unit
	e.face.X = cw / 2
	e.face.Y = faceY
	e.head.Transform.X = 0
	e.head.Transform.Y = 0
	e.positionMouthLocked()
}

// DriveMouth updates lip sync from a normalized 0..1 audio envelope level.
func (e *Engine) DriveMouth(level float64) {
	e.mu.Lock()
	next := MouthClosed
	if level >= e.thresholds.Open {
		next = MouthOpen
	} else if level >= e.thresholds.Small {
		next = MouthSmall
	}
	now := e.nowFn()
	if next == e.mouthState {
		e.mu.Unlock()
		return
	}
	if next == MouthClosed {
		if now.Before(e.mouthHoldUntil) {
			e.mu.Unlock()
			return
		}
	} else {
		if now.Before(e.mouthNextChange) {
			e.mu.Unlock()
			return
		}
		holdMS := MouthCloseHoldMS
		if isSingingExpr(e.expression) {
			holdMS = SingingMouthHoldMS
		}
		e.mouthHoldUntil = now.Add(time.Duration(holdMS) * time.Millisecond)
	}
	e.mouthState = next
	e.mouthNextChange = now.Add(MouthMinIntervalMS * time.Millisecond)
	e.mu.Unlock()
	_ = e.refreshMouth()
}

// CloseMouth immediately closes the mouth, bypassing hysteresis and throttle.
func (e *Engine) CloseMouth() {
	e.mu.Lock()
	e.mouthHoldUntil = time.Time{}
	e.mouthNextChange = time.Time{}
	if e.mouthState == MouthClosed {
		e.mu.Unlock()
		return
	}
	e.mouthState = MouthClosed
	e.mu.Unlock()
	_ = e.refreshMouth()
}

func (e *Engine) refreshMouth() error {
	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return nil
	}
	if e.pose != "" {
		ver := e.version
		e.mu.Unlock()
		return e.syncPoseMouth(ver)
	}
	src := e.expressionSourceLocked(e.expression)
	if src == nil {
		e.mu.Unlock()
		return nil
	}
	formToken := e.version
	e.mouthVersion++
	token := e.mouthVersion
	mouthPath := spriteURL(src.baseURL, e.expression, rigMouthFile(src.entry.Rig, e.mouthState))
	e.mu.Unlock()

	if err := e.loadTexture(mouthPath); err != nil {
		return err
	}
	e.mu.Lock()
	if e.destroyed || token != e.mouthVersion || formToken != e.version {
		e.mu.Unlock()
		return nil
	}
	e.mouth.SetTextureNow(mouthPath)
	e.mouth.Visible = true
	e.positionMouthLocked()
	e.mu.Unlock()
	e.notifyDirty()
	return nil
}

// SetAutoBlink enables or disables automatic blinking.
func (e *Engine) SetAutoBlink(on bool) {
	e.mu.Lock()
	e.autoBlink = on
	if !on || !ClosedEyesEnabled {
		if e.blinkTimer != nil {
			e.blinkTimer.Stop()
			e.blinkTimer = nil
		}
		e.mu.Unlock()
		_ = e.SetEye(EyeOpen)
		return
	}
	e.scheduleBlinkLocked()
	e.mu.Unlock()
}

// SetBreathing enables or disables breathing/nod/sway motion.
func (e *Engine) SetBreathing(on bool) {
	e.mu.Lock()
	e.breathing = on
	if !on {
		e.swayEnergy = 0
		e.underlay.Transform.ScaleX, e.underlay.Transform.ScaleY = e.unit, e.unit
		e.underlay.Transform.Rotation = 0
		e.body.Transform.ScaleX, e.body.Transform.ScaleY = e.unit, e.unit
		e.body.Transform.Rotation = 0
		e.body.Transform.Y = 0
		e.face.ScaleX, e.face.ScaleY = e.unit, e.unit
		e.face.Rotation = 0
		e.root.Rotation = 0
		e.root.X = e.baseX
		e.scalePartsLocked()
	}
	e.mu.Unlock()
	e.notifyDirty()
}

// SetReducedMotion 配置减少动态效果开关：开启后仅在淡入淡出期间请求逐帧刷新，
// 不由呼吸微摆常驻驱动 RAF，且不改动最终静帧姿态。
func (e *Engine) SetReducedMotion(on bool) {
	e.mu.Lock()
	if e.reducedMotion == on {
		e.mu.Unlock()
		return
	}
	e.reducedMotion = on
	if on {
		e.swayEnergy = 0
	}
	e.mu.Unlock()
	e.notifyDirty()
}

// FrameCount 返回 Tick 实际推进淡入淡出或姿态变换的累计次数（只读）。
func (e *Engine) FrameCount() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.frameCount
}

func (e *Engine) scheduleBlinkLocked() {
	if e.disableTimers || !ClosedEyesEnabled || !e.autoBlink || e.destroyed {
		return
	}
	if e.blinkTimer != nil {
		e.blinkTimer.Stop()
	}
	delay := time.Duration(BlinkMinMS+e.random()*(BlinkMaxMS-BlinkMinMS)) * time.Millisecond
	e.blinkTimer = time.AfterFunc(delay, func() {
		e.BlinkOnce()
	})
}

func (e *Engine) canBlinkLocked() bool {
	if !ClosedEyesEnabled {
		return false
	}
	src := e.expressionSourceLocked(e.expression)
	if src == nil {
		return false
	}
	if e.pose != "" {
		pose, ok := src.entry.Poses[e.pose]
		return ok && pose.Files.EyesClosed != ""
	}
	return src.entry.SupportsBlink
}

// BlinkOnce triggers a single 110ms blink cycle when allowed by the current form.
func (e *Engine) BlinkOnce() {
	e.mu.Lock()
	if e.destroyed || !ClosedEyesEnabled {
		e.mu.Unlock()
		return
	}
	if !e.canBlinkLocked() {
		e.scheduleBlinkLocked()
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	_ = e.SetEye(EyeClosed)
	if e.disableTimers {
		return
	}
	time.AfterFunc(BlinkClosedMS*time.Millisecond, func() {
		_ = e.SetEye(EyeOpen)
		e.mu.Lock()
		e.scheduleBlinkLocked()
		e.mu.Unlock()
	})
}

// SetEye updates the eye state (open/closed) on rig or pose layers.
func (e *Engine) SetEye(state EyeState) error {
	if !ClosedEyesEnabled && state == EyeClosed {
		return nil
	}
	e.mu.Lock()
	if e.eye == state || e.destroyed {
		e.mu.Unlock()
		return nil
	}
	e.eye = state
	formToken := e.version
	e.eyeVersion++
	token := e.eyeVersion
	src := e.expressionSourceLocked(e.expression)
	if e.pose != "" {
		if state != EyeClosed {
			e.pendingPoseEye = false
			if !e.headFadingLocked() {
				e.head.Visible = false
			}
			e.mu.Unlock()
			e.notifyDirty()
			return nil
		}
		if src != nil {
			if pose, ok := src.entry.Poses[e.pose]; ok && pose.Files.EyesClosed != "" {
				if e.headFadingLocked() {
					// head 仍在淡出整头，推迟到 fade 完成时再贴闭眼补丁，不提前 Commit。
					e.pendingPoseEye = true
					e.mu.Unlock()
					return nil
				}
				e.pendingPoseEye = false
				eyePath := spriteURL(src.baseURL, e.expression, pose.Files.EyesClosed)
				e.mu.Unlock()
				return e.applyPoseEyes(formToken, token, eyePath)
			}
		}
		e.pendingPoseEye = false
		e.mu.Unlock()
		return nil
	}
	e.pendingPoseEye = false
	if src == nil {
		e.mu.Unlock()
		return nil
	}
	hf := src.entry.Rig.HeadOpen
	if state == EyeClosed {
		hf = src.entry.Rig.HeadClosed
	}
	headPath := spriteURL(src.baseURL, e.expression, hf)
	e.mu.Unlock()

	if err := e.loadTexture(headPath); err != nil {
		return err
	}
	e.mu.Lock()
	if !e.destroyed && token == e.eyeVersion && formToken == e.version {
		e.head.SetTextureNow(headPath)
	}
	e.mu.Unlock()
	e.notifyDirty()
	return nil
}

// Tick advances fade transitions, 3-channel breathing, and speaking sway by deltaMS.
func (e *Engine) Tick(deltaMS float64) {
	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return
	}
	hadFade := e.fade != nil
	e.tickFadeLocked(deltaMS)
	if !e.breathing || e.reducedMotion {
		hadSway := e.swayEnergy > 0
		if e.swayEnergy > 0 {
			e.swayEnergy = math.Max(0, e.swayEnergy-deltaMS/SwayDecayMS)
		}
		if hadFade || hadSway {
			e.frameCount++
		}
		runPendingEye := e.pendingPoseEye && !e.headFadingLocked()
		e.mu.Unlock()
		if runPendingEye {
			e.applyPendingPoseEyes()
		}
		return
	}
	e.frameCount++
	e.elapsedMS += deltaMS
	seconds := e.elapsedMS / 1000.0

	inhale := (math.Sin(seconds*1.52-math.Pi/2) + 1) * 0.5
	sway := math.Sin(seconds*0.48+0.35)*0.72 + math.Sin(seconds*0.91+1.6)*0.28
	nod := math.Sin(seconds*0.67+2.1)*0.75 + math.Sin(seconds*1.37)*0.25

	scaleX := 1 + inhale*0.006
	scaleY := 1 + inhale*0.018

	cw, ch := e.manifest.Canvas.Width, e.manifest.Canvas.Height
	bottomPx := ch * e.manifest.Content.BottomYRatio
	u := e.unit

	if e.pose != "" {
		x := cw/2 + sway*3
		rot := sway * 0.004
		for _, layer := range []*FadeLayer{e.underlay, e.body} {
			layer.Transform.ScaleX = u * scaleX
			layer.Transform.ScaleY = u * scaleY
			layer.Transform.X = x
			layer.Transform.Y = bottomPx
			layer.Transform.Rotation = rot
		}
		e.face.ScaleX = u * scaleX
		e.face.ScaleY = u * scaleY
		e.face.X = x
		e.face.Y = bottomPx
		e.face.Rotation = rot
	} else {
		e.body.Transform.ScaleX = u * scaleX
		e.body.Transform.ScaleY = u * scaleY
		e.body.Transform.Y = bottomPx * (1 - scaleY)
		faceScale := u * (1 + inhale*0.0015)
		e.face.ScaleX = faceScale
		e.face.ScaleY = faceScale
		e.face.X = cw/2 + sway*4.5
		e.face.Y = ch*FacePivotYRatio - inhale*5 - nod*1.2
		e.face.Rotation = sway*0.0055 + nod*0.0015
	}

	if e.mouthState != MouthClosed {
		e.swayEnergy = 1
	} else if e.swayEnergy > 0 {
		e.swayEnergy = math.Max(0, e.swayEnergy-deltaMS/SwayDecayMS)
	}
	wave := math.Sin(e.elapsedMS/SwayPeriodMS) * e.swayEnergy
	e.root.Rotation = wave * SwayMaxRad
	e.root.X = e.baseX + wave*SwayMaxX

	runPendingEye := e.pendingPoseEye && !e.headFadingLocked()
	e.mu.Unlock()
	if runPendingEye {
		e.applyPendingPoseEyes()
	}
}

func (e *Engine) needsAnimationLocked() bool {
	if e.destroyed {
		return false
	}
	if e.reducedMotion {
		return e.fade != nil
	}
	return e.breathing || e.fade != nil || e.swayEnergy > 0 || isSingingExpr(e.expression)
}

// NeedsAnimation reports whether RequestAnimationFrame should keep running (idle = 0 FPS).
func (e *Engine) NeedsAnimation() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.needsAnimationLocked()
}

// AnimationIntervalMS 返回当前建议的动画推进间隔（毫秒）。
// 当仅有呼吸微摆在运行（无淡入淡出、无说话摇摆、嘴巴闭合且非唱歌）时返回 BreathingIntervalMS (~50ms / 20fps)，
// 其余需要全帧率推进的场景或无需动画时返回 0。
func (e *Engine) AnimationIntervalMS() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.destroyed || e.reducedMotion {
		return 0
	}
	if e.fade != nil || e.swayEnergy > 0 || e.mouthState != MouthClosed || isSingingExpr(e.expression) {
		return 0
	}
	if e.breathing {
		return BreathingIntervalMS
	}
	return 0
}

// Snapshot returns a read-only copy of all layer states and transforms for rendering.
func (e *Engine) Snapshot() FrameSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	snapLayer := func(name string, l *FadeLayer) FrameLayerSnapshot {
		return FrameLayerSnapshot{
			Name:      name,
			Visible:   l.Visible,
			Transform: l.Transform,
			BackPath:  l.BackPath,
			BackVis:   l.BackVisible,
			BackAlpha: l.BackAlpha,
			BackOff:   l.BackOffset,
			FrontPath: l.FrontPath,
			FrontAlp:  l.FrontAlpha,
		}
	}
	return FrameSnapshot{
		ViewportW: e.viewportW,
		ViewportH: e.viewportH,
		CanvasW:   e.manifest.Canvas.Width,
		CanvasH:   e.manifest.Canvas.Height,
		PackWidth: e.manifest.PackWidth,
		Root:      e.root,
		Underlay:  snapLayer("underlay", e.underlay),
		Body:      snapLayer("body", e.body),
		Face:      e.face,
		Head:      snapLayer("head", e.head),
		Mouth:     snapLayer("mouth", e.mouth),
		Singing:   isSingingExpr(e.expression),
		Animating: e.needsAnimationLocked(),
	}
}

func (e *Engine) posePoolLocked(expression string) []string {
	target := ResolveExpressionName(expression)
	src := e.expressionSourceLocked(target)
	if src == nil {
		return nil
	}
	raw := PosePoolFor(target)
	var out []string
	for _, id := range raw {
		if _, ok := src.entry.Poses[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (e *Engine) pickPoseLocked(expression string, reason poseReason) string {
	pool := e.posePoolLocked(expression)
	if len(pool) == 0 {
		return ""
	}
	if reason == poseReasonEmotionChange {
		e.poseCursor[expression] = 0
		return pool[0]
	}
	if reason == poseReasonEntry {
		return pool[e.poseCursor[expression]%len(pool)]
	}
	next := (e.poseCursor[expression] + 1) % len(pool)
	e.poseCursor[expression] = next
	return pool[next]
}

func (e *Engine) entryExpressionsLocked() []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(s string) {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, bare := range EntryExpressions() {
		if _, ok := e.manifest.Expressions[bare]; ok {
			add(bare)
		}
		for name := range e.manifest.Expressions {
			if len(name) > len(bare) && strings.HasSuffix(name, "_"+bare) {
				add(name)
			}
		}
	}
	return out
}

func (e *Engine) pickEntryLookLocked() (string, string) {
	type combo struct {
		expr  string
		index int
	}
	var combos []combo
	for _, expr := range e.entryExpressionsLocked() {
		if IsClosedEyesExpression(expr) {
			continue
		}
		if _, ok := e.manifest.Expressions[expr]; !ok {
			continue
		}
		pool := e.posePoolLocked(expr)
		if len(pool) == 0 {
			combos = append(combos, combo{expr: expr, index: 0})
		} else {
			for i := range pool {
				combos = append(combos, combo{expr: expr, index: i})
			}
		}
	}
	if len(combos) == 0 {
		return ResolveExpressionName(e.manifest.Fallback.Expression), ""
	}

	globalStageMu.Lock()
	prev := lastEntryLook
	globalStageMu.Unlock()

	var fresh []combo
	for _, c := range combos {
		if fmt.Sprintf("%s#%d", c.expr, c.index) != prev {
			fresh = append(fresh, c)
		}
	}
	from := fresh
	if len(from) == 0 {
		from = combos
	}
	idx := int(math.Floor(e.random() * float64(len(from))))
	if idx < 0 {
		idx = 0
	} else if idx >= len(from) {
		idx = len(from) - 1
	}
	pick := from[idx]

	globalStageMu.Lock()
	lastEntryLook = fmt.Sprintf("%s#%d", pick.expr, pick.index)
	globalStageMu.Unlock()

	e.poseCursor[pick.expr] = pick.index
	pool := e.posePoolLocked(pick.expr)
	if pick.index < len(pool) {
		return pick.expr, pool[pick.index]
	}
	return pick.expr, ""
}

func (e *Engine) scheduleIdlePoseLocked(delay time.Duration, reason poseReason) {
	if e.disableTimers || e.destroyed {
		return
	}
	if e.idlePoseTimer != nil {
		e.idlePoseTimer.Stop()
	}
	e.idlePoseTimer = time.AfterFunc(delay, func() {
		e.TryIdlePose(reason)
	})
}

// TryIdlePose attempts to transition to the next pose in the current expression's pool.
func (e *Engine) TryIdlePose(reason poseReason) {
	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return
	}
	if e.mouthState != MouthClosed || e.nowFn().Before(e.motionHoldUntil) {
		e.scheduleIdlePoseLocked(PoseRetryMS*time.Millisecond, reason)
		e.mu.Unlock()
		return
	}
	next := e.pickPoseLocked(e.expression, reason)
	if next == "" {
		e.mu.Unlock()
		return
	}
	if e.pose == next {
		if reason == poseReasonRotate {
			e.scheduleIdlePoseLocked(PoseRotateMS*time.Millisecond, poseReasonRotate)
		}
		e.mu.Unlock()
		return
	}
	expr := e.expression
	e.mu.Unlock()

	_ = e.ApplyPose(expr, next)

	e.mu.Lock()
	e.motionHoldUntil = e.nowFn().Add(MotionHoldMS * time.Millisecond)
	e.scheduleIdlePoseLocked(PoseRotateMS*time.Millisecond, poseReasonRotate)
	pool := e.posePoolLocked(e.expression)
	var prefetchPath string
	if len(pool) >= 2 {
		nextPose := pool[(e.poseCursor[e.expression]+1)%len(pool)]
		if src := e.expressionSourceLocked(e.expression); src != nil {
			if pose, ok := src.entry.Poses[nextPose]; ok && pose.Files.Full != "" {
				prefetchPath = spriteURL(src.baseURL, e.expression, pose.Files.Full)
			}
		}
	}
	e.mu.Unlock()
	if prefetchPath != "" {
		_ = e.loadTexture(prefetchPath)
	}
}

// BackgroundPath resolves the background asset path for (place, time) with default skin fallback.
func (e *Engine) BackgroundPath(place ScenePlace, t SceneTime) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if byTime, ok := e.manifest.Backgrounds[string(place)]; ok {
		if p := byTime[string(t)]; p != "" {
			return fmt.Sprintf("%s/%s", e.baseURL, strings.TrimLeft(p, "/")), true
		}
	}
	if byTime, ok := e.defaultManifest.Backgrounds[string(place)]; ok {
		if p := byTime[string(t)]; p != "" {
			return fmt.Sprintf("%s/%s", e.defaultBaseURL, strings.TrimLeft(p, "/")), true
		}
	}
	return "", false
}

// ThemeToTime maps server self.screen.set_theme light/dark to noon/night.
func ThemeToTime(theme string) SceneTime {
	if theme == "light" {
		return SceneNoon
	}
	return SceneNight
}

// Destroy releases timers and decrements global texture refcounts, unloading unreferenced textures.
func (e *Engine) Destroy() {
	e.mu.Lock()
	if e.destroyed {
		e.mu.Unlock()
		return
	}
	e.destroyed = true
	if e.blinkTimer != nil {
		e.blinkTimer.Stop()
		e.blinkTimer = nil
	}
	if e.idlePoseTimer != nil {
		e.idlePoseTimer.Stop()
		e.idlePoseTimer = nil
	}
	e.commitFadeLocked()
	e.pendingPoseEye = false
	paths := make([]string, 0, len(e.loaded))
	for p := range e.loaded {
		if e.inFlight[p] > 0 {
			// 存在并发在途 loadTexture：将引用归还和 Unload 延后到在途 Load 完成时执行，
			// 防止 Unload 先于迟到的 Load 执行导致缓存留下无主 keeper。
			e.pendingDestroy[p] = struct{}{}
			continue
		}
		paths = append(paths, p)
	}
	clear(e.loaded)
	loader := e.loader
	e.mu.Unlock()

	var toUnload []string
	globalStageMu.Lock()
	for _, p := range paths {
		left := globalTexRefs[p] - 1
		if left > 0 {
			globalTexRefs[p] = left
			continue
		}
		delete(globalTexRefs, p)
		toUnload = append(toUnload, p)
	}
	globalStageMu.Unlock()

	for _, p := range toUnload {
		loader.Unload(p)
	}
}

func rigMouthFile(rig RigFiles, s MouthState) string {
	switch s {
	case MouthOpen:
		return rig.MouthOpen
	case MouthSmall:
		return rig.MouthSmall
	default:
		return rig.MouthClosed
	}
}

func containsLayer(list []*FadeLayer, target *FadeLayer) bool {
	for _, l := range list {
		if l == target {
			return true
		}
	}
	return false
}

func mulberry32(seed uint32) func() float64 {
	t := seed
	return func() float64 {
		t += 0x6D2B79F5
		x := (t ^ (t >> 15)) * (1 | t)
		x ^= x + ((x ^ (x >> 7)) * (61 | x))
		return float64(x^(x>>14)) / 4294967296.0
	}
}
