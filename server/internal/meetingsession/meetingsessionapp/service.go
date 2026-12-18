package meetingsessionapp

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/domainkit/instant"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
	"github.com/nwverse/persona/server/internal/meetingsession"
	"github.com/nwverse/persona/server/internal/meetingsession/meetingsessionadapt"
	"github.com/nwverse/persona/server/internal/meetingsessionwire"
)

// saveTimeout bounds a best-effort settings write, matching the previous books' five-second timeout.
const saveTimeout = 5 * time.Second

// Service is the resident meeting-session hot-state book. It owns the three settings maps and their lazy load and
// sweep. Every field is unexported; the zero Service is not usable, and NewService is the only constructor.
type Service struct {
	store SettingsStore
	clock Clock

	canonicalMachine func(string) string
	sameMachine      func(a, b string) bool
	onSaveError      func(error)

	mu sync.Mutex

	turnsLoaded bool
	justLoaded  bool
	guestLoaded bool

	turns  map[string]*meetingsessionwire.TurnRecord
	justMe map[string]*meetingsessionwire.JustMeRecord
	guests map[string]*meetingsessionwire.GuestRecord
}

// NewService builds the resident book over store. A nil store keeps the marks in memory only (the previous books
// tolerated a missing store the same way).
func NewService(store SettingsStore, options ...Option) *Service {
	s := &Service{
		store:            store,
		clock:            systemClock{},
		canonicalMachine: func(machine string) string { return machine },
		sameMachine:      func(a, b string) bool { return a == b },
	}
	for _, option := range options {
		option(s)
	}
	return s
}

// Now is the injected clock as a core instant.
func (s *Service) Now() instant.Instant { return instant.At(s.clock.Now()) }

// machineKey is the composite map key: the canonical machine id, a slash and the session id.
func (s *Service) machineKey(machine, session string) string {
	return s.canonicalMachine(machine) + "/" + session
}

// loadTurnsLocked reads the turn book once and sweeps it at the current clock. The mutex is held.
func (s *Service) loadTurnsLocked(ctx context.Context) error {
	if !s.turnsLoaded {
		m := map[string]*meetingsessionwire.TurnRecord{}
		if s.store != nil {
			if _, err := s.store.Setting(ctx, TurnsKey, &m); err != nil {
				return fmt.Errorf("meeting turns unreadable: %w", err)
			}
		}
		if m == nil {
			m = map[string]*meetingsessionwire.TurnRecord{}
		}
		s.turns = m
		s.turnsLoaded = true
	}
	s.sweepTurnsLocked(s.Now())
	return nil
}

// loadJustMeLocked reads the Just me book once and sweeps it. The mutex is held; false is returned when it cannot be
// read, which callers translate into the conservative Just me answer.
func (s *Service) loadJustMeLocked(ctx context.Context) error {
	if !s.justLoaded {
		m := map[string]*meetingsessionwire.JustMeRecord{}
		if s.store != nil {
			if _, err := s.store.Setting(ctx, JustMeKey, &m); err != nil {
				return fmt.Errorf("just me turns unreadable: %w", err)
			}
		}
		if m == nil {
			m = map[string]*meetingsessionwire.JustMeRecord{}
		}
		s.justMe = m
		s.justLoaded = true
	}
	s.sweepJustMeLocked(s.Now())
	return nil
}

// loadGuestsLocked reads the guest book once. It does not sweep: the 30-day retention runs on a guest put, as before.
func (s *Service) loadGuestsLocked(ctx context.Context) error {
	if s.guestLoaded {
		return nil
	}
	m := map[string]*meetingsessionwire.GuestRecord{}
	if s.store != nil {
		if _, err := s.store.Setting(ctx, GuestsKey, &m); err != nil {
			return fmt.Errorf("guest conversations unreadable: %w", err)
		}
	}
	if m == nil {
		m = map[string]*meetingsessionwire.GuestRecord{}
	}
	s.guests = m
	s.guestLoaded = true
	return nil
}

// decodeTurn converts a persisted row to the core mark; a malformed row yields a failure the caller skips.
func decodeTurn(rec meetingsessionwire.TurnRecord) (meetingsession.Turn, meetingsession.Fail) {
	return outcome.Unpack(meetingsessionadapt.TurnFromRecord(rec))
}

// decodeJustMe converts a persisted Just me row to the core mark.
func decodeJustMe(rec meetingsessionwire.JustMeRecord) (meetingsession.JustMe, meetingsession.Fail) {
	return outcome.Unpack(meetingsessionadapt.JustMeFromRecord(rec))
}

// sweepTurnsLocked applies the pure expiry rule to every turn. The mutex is held.
func (s *Service) sweepTurnsLocked(now instant.Instant) {
	for key, rec := range s.turns {
		turn, fail := decodeTurn(*rec)
		if fail != nil {
			continue // a row the core rejects is left untouched rather than silently dropped
		}
		switch action := meetingsession.TurnSweep(turn, now); {
		case action.IsDrop():
			delete(s.turns, key)
		case action.IsCloseRunMax():
			next := turn.EndAt(now)
			row := meetingsessionadapt.TurnToRecord(next)
			s.turns[key] = &row
		}
	}
}

// sweepJustMeLocked applies the pure Just me expiry rule. The mutex is held.
func (s *Service) sweepJustMeLocked(now instant.Instant) {
	for key, rec := range s.justMe {
		mark, fail := decodeJustMe(*rec)
		if fail != nil {
			continue
		}
		if meetingsession.JustMeSweep(mark, now).IsDrop() {
			delete(s.justMe, key)
		}
	}
}

// saveTurnsLocked writes the turn book best effort. The mutex is held.
func (s *Service) saveTurnsLocked() {
	s.saveLocked(TurnsKey, s.turns)
}

// saveJustMeLocked writes the Just me book best effort. The mutex is held.
func (s *Service) saveJustMeLocked() {
	s.saveLocked(JustMeKey, s.justMe)
}

// saveGuestsLocked writes the guest book with a detached context, matching the previous guest save. The mutex is held.
func (s *Service) saveGuestsLocked(ctx context.Context) error {
	if s.store == nil {
		return nil
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	if err := s.store.PutSetting(sctx, GuestsKey, s.guests); err != nil {
		s.reportSaveError(err)
		return err
	}
	return nil
}

// saveLocked writes one book with a background timeout and reports any failure without losing the in-memory marks.
func (s *Service) saveLocked(key string, value any) {
	if s.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), saveTimeout)
	defer cancel()
	if err := s.store.PutSetting(ctx, key, value); err != nil {
		s.reportSaveError(err)
	}
}

func (s *Service) reportSaveError(err error) {
	if s.onSaveError != nil {
		s.onSaveError(err)
	}
}
