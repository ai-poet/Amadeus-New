package host

import (
	"encoding/json"
	"testing"
)

type appointmentBackend struct {
	fullFakeBackend
	owner    string
	booked   Appointment
	attempts int
}

func (a *appointmentBackend) SyncAppointment(owner string, item Appointment) (AlarmCapabilities, error) {
	a.owner = owner
	a.booked = item
	a.attempts++
	return AlarmCapabilities{LocalAppointments: true, Appointments: []Appointment{item}}, nil
}
func TestContactAppointmentDispatchScopedAndIsolated(t *testing.T) {
	const local = "http://127.0.0.1:8282"
	const remote = "https://remote.test"
	backend := &appointmentBackend{}
	b := NewBridge(BridgeOptions{Host: backend, AllowedOrigins: []string{local, remote}, UIProof: "trusted"})
	call := func(origin, proof string) Response {
		raw, ok := b.HandleMessage(origin, `{"id":"a","uiProof":"`+proof+`","op":"alarm.sync","args":{"subject":"current","appointment":{"op":"book","occurrenceId":"one","invitationId":"two","actionId":"three","triggerAt":1798891200000,"zone":"America/New_York","method":"call"}}}`)
		var response Response
		if !ok || json.Unmarshal(raw, &response) != nil {
			t.Fatal("no reply")
		}
		return response
	}
	if call(remote, "trusted").OK || call(local, "").OK || !call(local, "trusted").OK {
		t.Fatal("local UI proof")
	}
	if backend.attempts != 1 || backend.owner != "current" || backend.booked.ActionID != "three" || backend.booked.OccurrenceID != "one" ||
		backend.booked.InvitationID != "two" || backend.booked.Zone != "America/New_York" || backend.booked.Method != "call" ||
		backend.booked.TriggerAt != 1798891200000 || backend.syncedAlarms != nil {
		t.Fatal("appointment lost or manager replaced")
	}
}
