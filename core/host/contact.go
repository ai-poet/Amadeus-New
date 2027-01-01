package host

// Local-only extension of stage.syncState. No quote, prompt or account names.
type ContactPrefs struct {
	Mode     string `json:"mode"`
	Enabled  bool   `json:"enabled"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Quiet    string `json:"quiet"`
	Until    int64  `json:"until"`
	Meeting  bool   `json:"meeting"`
	Calls    bool   `json:"calls"`
	Bubbles  bool   `json:"bubbles"`
	Greeting bool   `json:"greeting"`
}
type ContactIDs struct {
	OccurrenceID string `json:"occurrenceId"`
	InvitationID string `json:"invitationId"`
	ActionID     string `json:"actionId"`
}
type ContactCommand struct {
	ContactIDs
	Subject string        `json:"subject"`
	Op      string        `json:"op"`
	Prefs   *ContactPrefs `json:"prefs,omitempty"`
}
type ContactStatus struct {
	Paused    bool        `json:"paused"`
	Cooldown  int64       `json:"cooldown"`
	Unread    *ContactIDs `json:"unread,omitempty"`
	ExpiresAt int64       `json:"expiresAt,omitempty"`
}

// Appointment is a device-local one-shot. Manager alarm sync cannot replace it.
type Appointment struct {
	ContactIDs
	Op        string `json:"op,omitempty"`
	TriggerAt int64  `json:"triggerAt"`
	Zone      string `json:"zone"`
	Method    string `json:"method"`
	State     string `json:"state,omitempty"`
}
