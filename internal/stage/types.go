package stage

import "slices"

// SkinID selects a sprite skin pack.
type SkinID string

const (
	SkinDefault   SkinID = "default"
	SkinChristmas SkinID = "christmas"
)

// Emotion is one of the 21 emotions emitted by cyber-spirit-server llm messages.
type Emotion string

const (
	EmotionNeutral     Emotion = "neutral"
	EmotionHappy       Emotion = "happy"
	EmotionLaughing    Emotion = "laughing"
	EmotionFunny       Emotion = "funny"
	EmotionSad         Emotion = "sad"
	EmotionAngry       Emotion = "angry"
	EmotionCrying      Emotion = "crying"
	EmotionLoving      Emotion = "loving"
	EmotionEmbarrassed Emotion = "embarrassed"
	EmotionSurprised   Emotion = "surprised"
	EmotionListenSong  Emotion = "listen_song"
	EmotionThinking    Emotion = "thinking"
	EmotionWinking     Emotion = "winking"
	EmotionCool        Emotion = "cool"
	EmotionRelaxed     Emotion = "relaxed"
	EmotionSing        Emotion = "sing"
	EmotionKissy       Emotion = "kissy"
	EmotionConfident   Emotion = "confident"
	EmotionSleepy      Emotion = "sleepy"
	EmotionSilly       Emotion = "silly"
	EmotionConfused    Emotion = "confused"
)

var AllEmotions = []Emotion{
	EmotionNeutral, EmotionHappy, EmotionLaughing, EmotionFunny, EmotionSad,
	EmotionAngry, EmotionCrying, EmotionLoving, EmotionEmbarrassed, EmotionSurprised,
	EmotionListenSong, EmotionThinking, EmotionWinking, EmotionCool, EmotionRelaxed,
	EmotionSing, EmotionKissy, EmotionConfident, EmotionSleepy, EmotionSilly,
	EmotionConfused,
}

var emotionLabels = map[Emotion]string{
	EmotionNeutral:     "平静",
	EmotionHappy:       "高兴",
	EmotionLaughing:    "大笑",
	EmotionFunny:       "好笑",
	EmotionSad:         "低落",
	EmotionAngry:       "生气",
	EmotionCrying:      "难过",
	EmotionLoving:      "温柔",
	EmotionEmbarrassed: "害羞",
	EmotionSurprised:   "惊讶",
	EmotionListenSong:  "听歌",
	EmotionThinking:    "思考",
	EmotionWinking:     "眨眼",
	EmotionCool:        "得意",
	EmotionRelaxed:     "放松",
	EmotionSing:        "唱歌",
	EmotionKissy:       "亲昵",
	EmotionConfident:   "自信",
	EmotionSleepy:      "犯困",
	EmotionSilly:       "犯傻",
	EmotionConfused:    "困惑",
}

// EmotionLabel maps an emotion key to its two-character Chinese HUD label.
// Unknown keys are returned verbatim so server additions stay visible.
func EmotionLabel(emotion string) string {
	if emotion == "" {
		return ""
	}
	if label, ok := emotionLabels[Emotion(emotion)]; ok {
		return label
	}
	return emotion
}

// SingingFxState mirrors singingFx.ts.
type SingingFxState struct {
	Active   bool
	Animated bool
}

func IsSingingEmotion(emotion Emotion) bool {
	return emotion == EmotionSing
}

func ComputeSingingFxState(emotion Emotion, reducedMotion bool) SingingFxState {
	active := IsSingingEmotion(emotion)
	return SingingFxState{
		Active:   active,
		Animated: active && !reducedMotion,
	}
}

// EyeState / MouthState / ScenePlace / SceneTime mirror stage/types.ts.
type EyeState string

const (
	EyeOpen   EyeState = "open"
	EyeClosed EyeState = "closed"
)

type MouthState string

const (
	MouthClosed MouthState = "closed"
	MouthSmall  MouthState = "small"
	MouthOpen   MouthState = "open"
)

type ScenePlace string

const (
	SceneDesk   ScenePlace = "desk"
	SceneLounge ScenePlace = "lounge"
)

type SceneTime string

const (
	SceneNoon  SceneTime = "noon"
	SceneNight SceneTime = "night"
)

// MotionAction is one of the 22 firmware / stage motion actions.
type MotionAction string

var MotionActions = []MotionAction{
	"wave", "beckon", "cheer", "stretch", "shake", "clap", "shrug", "think",
	"dance", "surprise", "sayhi", "shy", "angry", "giggle", "droop", "sob",
	"freeze", "hug", "facepalm", "wink", "salute", "reset",
}

func IsMotionAction(v string) bool {
	return slices.Contains(MotionActions, MotionAction(v))
}

// Vec2 is a 2D point or offset.
type Vec2 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// CanvasSize is the logical coordinate canvas dimensions (1024x1024).
type CanvasSize struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// FallbackSpec defines fallback expression/eye/mouth.
type FallbackSpec struct {
	Expression string     `json:"expression"`
	Eye        EyeState   `json:"eye"`
	Mouth      MouthState `json:"mouth"`
}

// MotionSpec maps a motion action to an expression + optional pose.
type MotionSpec struct {
	Expression string  `json:"expression"`
	Pose       *string `json:"pose"`
}

// StageContent holds normalized ratios measured by build-sprites.mjs.
type StageContent struct {
	WidthRatio        float64 `json:"widthRatio"`
	HeightRatio       float64 `json:"heightRatio"`
	CenterXRatio      float64 `json:"centerXRatio"`
	TopYRatio         float64 `json:"topYRatio"`
	BottomYRatio      float64 `json:"bottomYRatio"`
	MouthYRatio       float64 `json:"mouthYRatio"`
	MouthOpenRatioMax float64 `json:"mouthOpenRatioMax"`
	HeightSpread      float64 `json:"heightSpread"`
	HeadWidthSpread   float64 `json:"headWidthSpread"`
	TopYSpread        float64 `json:"topYSpread"`
	CenterXSpread     float64 `json:"centerXSpread"`
}

// MouthOffsets are offsets relative to packWidth (closed mouth is origin).
type MouthOffsets struct {
	Small *Vec2 `json:"small,omitempty"`
	Open  *Vec2 `json:"open,omitempty"`
}

// RigFiles lists the 6 base rig sprites for an expression.
type RigFiles struct {
	Body        string `json:"body"`
	HeadOpen    string `json:"headOpen"`
	HeadClosed  string `json:"headClosed"`
	MouthClosed string `json:"mouthClosed"`
	MouthSmall  string `json:"mouthSmall"`
	MouthOpen   string `json:"mouthOpen"`
}

// PoseFiles lists the full pose sprite plus optional eye/mouth overlays.
type PoseFiles struct {
	Full       string `json:"full"`
	EyesClosed string `json:"eyesClosed"`
	MouthSmall string `json:"mouthSmall"`
	MouthOpen  string `json:"mouthOpen"`
}

// PoseEntry describes a layered pose under an expression.
type PoseEntry struct {
	Kind         string        `json:"kind"`
	MouthOffsets *MouthOffsets `json:"mouthOffsets,omitempty"`
	Files        PoseFiles     `json:"files"`
}

// ExpressionEntry describes one expression directory in manifest.json.
type ExpressionEntry struct {
	SupportsBlink bool                 `json:"supportsBlink"`
	Underlay      string               `json:"underlay"`
	MouthOffsets  *MouthOffsets        `json:"mouthOffsets,omitempty"`
	Rig           RigFiles             `json:"rig"`
	Poses         map[string]PoseEntry `json:"poses"`
}

// SpriteManifest is the normalized runtime sprite manifest.
type SpriteManifest struct {
	Version     int                          `json:"version"`
	Canvas      CanvasSize                   `json:"canvas"`
	PackWidth   float64                      `json:"packWidth"`
	LayerOrder  []string                     `json:"layerOrder"`
	Fallback    FallbackSpec                 `json:"fallback"`
	EmotionMap  map[Emotion][]string         `json:"emotionMap"`
	MotionMap   map[string]MotionSpec        `json:"motionMap"`
	Expressions map[string]ExpressionEntry   `json:"expressions"`
	Backgrounds map[string]map[string]string `json:"backgrounds"`
	Content     StageContent                 `json:"content"`
	BaseURL     string                       `json:"baseUrl,omitempty"`
}
