package config

import (
	"strings"
	"time"
)

// Assist is [assist]: the remote model that answers questions about your conversations.
type Assist struct {
	Endpoint     string      `toml:"endpoint"` // OpenAI-compatible chat completions URL; empty off
	Model        string      `toml:"model"`
	KeyRef       string      `toml:"key_ref"` // keyring entry name, never the key
	Rooms        []string    `toml:"rooms"`   // place vocabulary allow list
	Except       []string    `toml:"except"`  // deny list, used when Rooms is empty
	Encrypted    bool        `toml:"encrypted"`
	Budget       int         `toml:"budget"`         // tokens; 0 DefaultModelBudget
	MaxPerMinute int         `toml:"max_per_minute"` // 0 DefaultModelPerMinute
	Timeout      string      `toml:"timeout"`        // a duration; empty DefaultModelTimeout
	Rewrite      ModelPrompt `toml:"rewrite"`
	Summary      ModelPrompt `toml:"summary"`
	ThreadName   ModelPrompt `toml:"thread_name"`
	Todo         ModelPrompt `toml:"todo"`
	TodoRooms    int         `toml:"todo_rooms"`
}

// DeviceAssist is [assist] in device.toml: whether this device names threads.
type DeviceAssist struct {
	NameThreads      bool `toml:"name_threads"`
	NameThreadsAfter int  `toml:"name_threads_after"` // replies; 0 DefaultNameThreadsAfter
}

// ModelPrompt is one [assist.*] task: its instruction and the bounds on its answer.
type ModelPrompt struct {
	System      string   `toml:"system"` // empty is the built-in default
	Prompt      string   `toml:"prompt"` // empty is the built-in default
	MaxTokens   int      `toml:"max_tokens"`
	Temperature float64  `toml:"temperature"`
	Effort      string   `toml:"reasoning_effort"`
	Model       string   `toml:"model"`  // empty is [assist] model
	Budget      int      `toml:"budget"` // tokens; 0 is [assist] budget
	Stop        []string `toml:"stop"`
}

// AssistEnabled reports whether there is an endpoint to ask at all.
func (c Assist) AssistEnabled() bool { return strings.TrimSpace(c.Endpoint) != "" }

// BudgetOrDefault is how many tokens of conversation may be quoted.
func (c Assist) BudgetOrDefault() int {
	if c.Budget <= 0 {
		return DefaultModelBudget
	}
	return c.Budget
}

// TimeoutOrDefault bounds one request.
func (c Assist) TimeoutOrDefault() time.Duration {
	return durationOr(c.Timeout, DefaultModelTimeout)
}

// RateOrDefault is how many requests a minute may go out.
func (c Assist) RateOrDefault() int {
	if c.MaxPerMinute <= 0 {
		return DefaultModelPerMinute
	}
	return c.MaxPerMinute
}

// Model-layer defaults.
const (
	DefaultModelBudget    = 1500
	DefaultModelTimeout   = 4 * time.Second
	DefaultModelPerMinute = 20
	// DefaultNameThreadsAfter is how many replies a thread carries before it is named.
	DefaultNameThreadsAfter = 2
)

// NameThreadsAfterOrDefault is how many replies a thread needs before it is named.
func (c DeviceAssist) NameThreadsAfterOrDefault() int {
	if c.NameThreadsAfter > 0 {
		return c.NameThreadsAfter
	}
	return DefaultNameThreadsAfter
}

// Agent is [agent.*]: what kith-mcp may read and write.
type Agent struct {
	Read  AgentRead  `toml:"read"`
	Write AgentWrite `toml:"write"`
	// Links is the link kith-mcp gives each message: "native" (the default), its own
	// network's where it has one, or "kith", kith's own everywhere.
	Links string `toml:"links"`
}

// AgentRead is [agent.read]: the rooms an assistant may read.
type AgentRead struct {
	Rooms     []string `toml:"rooms"`  // place vocabulary; empty shares nothing
	Except    []string `toml:"except"` // subtracted from Rooms
	Encrypted bool     `toml:"encrypted"`
	// People hands an assistant what the phonebook says of the people it sees.
	People bool `toml:"people"`
}

// Phonebook is [phonebook]: the folder of people's files kith shares with other
// programs (internal/phonebook).
type Phonebook struct {
	// Dir is the folder; empty is $XDG_DATA_HOME/phonebook.
	Dir string `toml:"dir"`
}

// AgentWrite is [agent.write]: where an assistant may draft, and where it may send.
type AgentWrite struct {
	Rooms     []string `toml:"rooms"`  // intersected with what Read allows
	Except    []string `toml:"except"` // deny list, used when Rooms is empty
	Encrypted bool     `toml:"encrypted"`
	Send      []string `toml:"send"`     // where it posts unreviewed
	Cooldown  string   `toml:"cooldown"` // a duration
	// QueueLimit is how many messages may wait to go out to one room; nil is the default.
	QueueLimit *int `toml:"queue_limit"`
	// Hours are when it may send; a send outside them is scheduled for the next opening.
	Hours []AgentHours `toml:"hours"`
}

// Send is [send]: where `kith send` may send.
type Send struct {
	Rooms []string `toml:"rooms"` // place vocabulary; empty is nowhere
}

// AgentHours is one [[agent.write.hours]]: when an assistant may send to some rooms.
type AgentHours struct {
	Match string   `toml:"match"` // one place-vocabulary entry; empty is every room
	When  string   `toml:"when"`  // a daily window, "09:00-18:00"
	Days  []string `toml:"days"`  // "mon".."sun"; empty is every day
}
