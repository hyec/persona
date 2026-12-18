// Package meetingsessionwire is the domain-neutral contract for the authoritative hot state of one meeting
// session: the attending turn, the just-me turn and the room binding. It carries only wire shapes, closed
// values and the frozen settings rows the hub persists; it names no recorder, provider or extension. The
// pure rules live in internal/meetingsession and the settings-backed resident service in its application
// package, which converts between these shapes and the core.
//
// The settings rows below keep the exact JSON shape of the pre-domain books (assistant.meeting_turns,
// assistant.just_me_turns and assistant.guests) so a hub upgrade reads and writes the same bytes.
//
//persona:layer contract
package meetingsessionwire

import (
	"time"

	"github.com/nwverse/persona/server/internal/wireids"
)

// Phase is the lifecycle phase of a meeting session's attending turn.
type Phase string

const (
	// PhaseIdle is no attending turn mark.
	PhaseIdle Phase = "idle"
	// PhaseSending is a turn batch marked sent but not yet seen started.
	PhaseSending Phase = "sending"
	// PhaseRunning is a turn seen started and not yet seen ended.
	PhaseRunning Phase = "running"
	// PhaseEnded is a turn whose end was seen or recovered.
	PhaseEnded Phase = "ended"
)

// DomainID is the neutral reference to the durable recording or meeting document a session mark points at.
// It is the pre-domain "recording" id, renamed for a domain-neutral contract.
type DomainID string

// SessionKey identifies one Agent or assistant session on one machine. It is comparable and keys the
// in-memory books; the persisted map key is the canonical "machine/session" string.
type SessionKey struct {
	Machine wireids.MachineID `json:"machine_id"`
	Session wireids.SessionID `json:"session_id"`
}

// TurnMark is the neutral read model of one attending meeting-turn mark.
type TurnMark struct {
	Key      SessionKey `json:"key"`
	DomainID DomainID   `json:"domain_id,omitempty"`
	SentAt   time.Time  `json:"sent_at"`
	Started  bool       `json:"started,omitempty"`
	EndedAt  time.Time  `json:"ended_at,omitzero"`
	Persona  bool       `json:"persona,omitempty"`
}

// JustMeMark is the neutral read model of one owner-private just-me turn mark.
type JustMeMark struct {
	Key     SessionKey `json:"key"`
	SentAt  time.Time  `json:"sent_at"`
	Started bool       `json:"started,omitempty"`
	EndedAt time.Time  `json:"ended_at,omitzero"`
	Held    bool       `json:"held,omitempty"`
}

// RoomKind is the closed vocabulary of a RoomBinding's kind. The zero RoomKind is no room kind; only the constants
// below name one. It is a named string so the wire contract never carries a bare "Kind" string, while its JSON value
// stays the historical literal.
type RoomKind string

const (
	// RoomKindMeeting marks a meeting's room conversation. Its JSON value is the historical guestKindMeeting
	// literal "meeting", identical to GuestKindMeeting.
	RoomKindMeeting RoomKind = "meeting"
)

// RoomBinding is the neutral read model of a meeting room conversation bound to a session.
type RoomBinding struct {
	Key      SessionKey `json:"key"`
	DomainID DomainID   `json:"domain_id,omitempty"`
	Tools    []string   `json:"tools,omitempty"`
	Kind     RoomKind   `json:"kind,omitempty"`
}

// Snapshot is one session's aggregate hot state for a read. A nil Turn/JustMe/Room means that mark is absent.
type Snapshot struct {
	Key      SessionKey   `json:"key"`
	Phase    Phase        `json:"phase"`
	Turn     *TurnMark    `json:"turn,omitempty"`
	JustMe   *JustMeMark  `json:"just_me,omitempty"`
	Room     *RoomBinding `json:"room,omitempty"`
	DomainID DomainID     `json:"domain_id,omitempty"`
	Revision int64        `json:"revision"`
}

// TurnRecord is the frozen assistant.meeting_turns map value. Its tags are the historical JSON shape and must stay
// byte-compatible with the pre-domain turn book; in particular the domain reference still serializes under the
// historical "recording" name even though the Go field is domain-neutral.
type TurnRecord struct {
	MachineID wireids.MachineID `json:"machine_id"`
	SessionID wireids.SessionID `json:"session_id"`
	DomainID  DomainID          `json:"recording"`
	SentAt    time.Time         `json:"sent_at"`
	Started   bool              `json:"started,omitempty"`
	EndedAt   time.Time         `json:"ended_at,omitzero"`
	Persona   bool              `json:"persona,omitempty"`
}

// JustMeRecord is the frozen assistant.just_me_turns map value, byte-compatible with justMeTurn.
type JustMeRecord struct {
	MachineID wireids.MachineID `json:"machine_id"`
	SessionID wireids.SessionID `json:"session_id"`
	SentAt    time.Time         `json:"sent_at"`
	Started   bool              `json:"started,omitempty"`
	EndedAt   time.Time         `json:"ended_at,omitzero"`
	Held      bool              `json:"held,omitempty"`
}

// GuestKind is the closed vocabulary of the assistant.guests "kind" discriminator. The zero GuestKind is a plain
// guest conversation with no special kind (the historical empty string). The known values are the kinds the hub
// writes today; a value from a newer peer is still decoded as this named string and preserved opaquely so the map
// round-trips byte-for-byte, which is why the type stays string-backed rather than rejecting unknown values.
type GuestKind string

const (
	// GuestKindPlain is the zero value: an ordinary guest conversation with no kind.
	GuestKindPlain GuestKind = ""
	// GuestKindMeeting marks a meeting's room conversation. It is the historical guestKindMeeting value.
	GuestKindMeeting GuestKind = "meeting"
	// GuestKindBotHandoff is a proxy-reply guest (historical guestKindBotHandoff).
	GuestKindBotHandoff GuestKind = "bot_handoff"
	// GuestKindBotGroup is a group @bot guest (historical guestKindBotGroup).
	GuestKindBotGroup GuestKind = "bot_group"
	// GuestKindLarkXDM is an allowlisted one-to-one larkx chat visitor (historical larkxdm.GuestKind).
	GuestKindLarkXDM GuestKind = "larkx_dm"
)

// GuestRecord is one assistant.guests map value. It carries every guest kind so the map round-trips unchanged; the
// session domain reads the meeting-room subset (GuestKindMeeting), and the other kinds are preserved opaquely. The tags
// are the historical JSON shape, including the domain reference under "recording".
type GuestRecord struct {
	MachineID      wireids.MachineID `json:"machine_id"`
	Tools          []string          `json:"tools"`
	At             time.Time         `json:"at"`
	Kind           GuestKind         `json:"kind,omitempty"`
	DomainID       DomainID          `json:"recording,omitempty"`
	Handoff        string            `json:"handoff,omitempty"`
	Group          string            `json:"group,omitempty"`
	LarkxDM        string            `json:"larkx_dm,omitempty"`
	RuntimeSession string            `json:"runtime_session,omitempty"`
}
