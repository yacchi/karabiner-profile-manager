package main

import "time"

// Clock is the state machine's only source of time, so tests can drive it
// synthetically.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// SystemClock is the real-time Clock used by the daemon.
var SystemClock Clock = systemClock{}

// Action is what the state machine wants the caller to do.
type Action int

const (
	// ActionNone means: do nothing at all.
	ActionNone Action = iota
	// ActionExternal means: switch to the external-keyboard profile.
	ActionExternal
	// ActionBuiltin means: switch to the built-in-keyboard profile.
	ActionBuiltin
)

func (a Action) String() string {
	switch a {
	case ActionExternal:
		return "switch-external"
	case ActionBuiltin:
		return "switch-builtin"
	default:
		return "none"
	}
}

func actionFor(present bool) Action {
	if present {
		return ActionExternal
	}
	return ActionBuiltin
}

// Config holds the tunables of the state machine.
type Config struct {
	Debounce        time.Duration
	Settle          time.Duration
	GuardMax        int
	GuardWindow     time.Duration
	GuardPause      time.Duration
	SwitchOnStartup bool
}

// Result is the outcome of feeding one observation to the state machine.
type Result struct {
	Action Action
	// GuardTripped is true on the single observation where the circuit
	// breaker fired.
	GuardTripped bool
	// GuardPausedUntil is meaningful when GuardTripped is true.
	GuardPausedUntil time.Time
}

// Machine is the pure, deterministic decision core. It is edge triggered: it
// acts only on an accepted transition and never re-asserts a steady state, so
// a manual profile override survives until the next physical connect or
// disconnect.
type Machine struct {
	cfg   Config
	clock Clock

	started  bool
	accepted bool

	pendingActive bool
	pendingValue  bool
	pendingSince  time.Time

	settleUntil time.Time
	pauseUntil  time.Time
	switches    []time.Time
}

// NewMachine creates a Machine. A nil clock means real time.
func NewMachine(cfg Config, clock Clock) *Machine {
	if clock == nil {
		clock = SystemClock
	}
	return &Machine{cfg: cfg, clock: clock}
}

// Start adopts the current world state as the baseline. With
// SwitchOnStartup it also matches reality once; otherwise it stays quiet.
func (m *Machine) Start(present bool) Result {
	m.started = true
	m.accepted = present
	m.pendingActive = false
	if !m.cfg.SwitchOnStartup {
		return Result{Action: ActionNone}
	}
	return m.issue(present)
}

// Observe feeds one "is a matched external keyboard present right now"
// sample to the machine and returns what should happen.
func (m *Machine) Observe(present bool) Result {
	if !m.started {
		return m.Start(present)
	}
	now := m.clock.Now()

	// SETTLE: after a switch the IORegistry churns; ignore everything.
	if now.Before(m.settleUntil) {
		return Result{Action: ActionNone}
	}
	// GUARD: switching is suspended. Keep any pending observation intact so
	// that a change made during the pause is applied once it lifts.
	if now.Before(m.pauseUntil) {
		return Result{Action: ActionNone}
	}
	if present == m.accepted {
		m.pendingActive = false
		return Result{Action: ActionNone}
	}
	// DEBOUNCE: the new state must hold continuously.
	if !m.pendingActive || m.pendingValue != present {
		m.pendingActive = true
		m.pendingValue = present
		m.pendingSince = now
		return Result{Action: ActionNone}
	}
	if now.Sub(m.pendingSince) < m.cfg.Debounce {
		return Result{Action: ActionNone}
	}

	m.accepted = present
	m.pendingActive = false
	return m.issue(present)
}

// Accepted reports the state the machine currently believes to be true.
func (m *Machine) Accepted() bool { return m.accepted }

func (m *Machine) issue(present bool) Result {
	now := m.clock.Now()
	m.settleUntil = now.Add(m.cfg.Settle)

	kept := m.switches[:0]
	for _, t := range m.switches {
		if now.Sub(t) < m.cfg.GuardWindow {
			kept = append(kept, t)
		}
	}
	m.switches = append(kept, now)

	res := Result{Action: actionFor(present)}
	if m.cfg.GuardMax > 0 && len(m.switches) > m.cfg.GuardMax {
		m.pauseUntil = now.Add(m.cfg.GuardPause)
		m.switches = nil
		res.GuardTripped = true
		res.GuardPausedUntil = m.pauseUntil
	}
	return res
}
