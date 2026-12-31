package host

// PlayCue uses elapsed playback time. IssuedAtMs is diagnostic wall time only.
type PlayCue struct {
	V          int    `json:"v"`
	OwnerEpoch uint64 `json:"ownerEpoch"`
	Seq        uint64 `json:"seq"`
	ID         string `json:"id"`
	Skin       string `json:"skin"`
	ElapsedMs  int64  `json:"elapsedMs"`
	IssuedAtMs int64  `json:"issuedAtMs"`
	Seed       uint32 `json:"seed"`
	Reason     string `json:"reason"`
	Action     string `json:"action"`
}
type IdleHistory struct {
	Recent []string         `json:"recent"`
	Until  map[string]int64 `json:"until"`
	Seed   uint32           `json:"seed"`
}
