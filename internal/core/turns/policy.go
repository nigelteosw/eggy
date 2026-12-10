package turns

import (
	"strings"

	"github.com/nigelteosw/eggy/internal/core/agent"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/ports"
)

// Policy is what differs between kinds of turn: whether it carries ambient
// recent-conversation history, whether its exchange is recorded, and what to
// attribute the messages to.
type Policy struct {
	IncludeRecentHistory bool
	RecordConversation   bool
	// RecordReply records the delivered reply alone, without the input. A
	// scheduled turn sets it: its instruction is not something the owner said
	// just now, but what it told them is, and both the next run of the same
	// schedule and the owner's own answer are read against it. It is not
	// RecordConversation because that also makes the turn steerable.
	RecordReply bool
	Source      string
	// Extra are system messages appended after the shared instructions, for
	// rules that govern one kind of turn only. Keeping them here rather than in
	// agent.Instructions is what stops one turn kind's rules from riding along
	// on every other turn -- see agent.ScheduledTurnMessage.
	Extra []ports.Message
	// SuppressSilentReply lets a turn conclude there is nothing worth saying.
	// Only the heartbeat sets it: every other kind of turn answers something
	// the owner asked for and must always deliver.
	SuppressSilentReply bool
	// IncludeWatchDocument appends the watch list as a per-turn system
	// message. Only the heartbeat sets it: the document is the heartbeat's
	// own working memory and has no bearing on a turn the owner is present
	// for.
	IncludeWatchDocument bool
	// InputAlreadyRecorded marks a turn whose input is a message the
	// conversation already holds: a steer that its turn never got to read,
	// re-run as a turn of its own. Recording it a second time would show the
	// owner saying the same thing twice.
	InputAlreadyRecorded bool
	// Kind labels the turn in its trace: ports.TraceKindOwner,
	// TraceKindScheduled or TraceKindHeartbeat. It records which entry point
	// ran, which is the first thing worth knowing about a turn nobody
	// remembers asking for.
	Kind string
}

// ReadOnlyTools is the floor every restricted turn starts from.
//
// read_file and terminal resolve their workspace from session state, so a
// read-only turn needs workspace_open/close to have anything to read. Both
// stay read-only: an attached checkout has no branch, and the write
// primitives remain off this list.
func ReadOnlyTools() agent.RunOptions {
	return agent.RunOptions{AllowedTools: map[string]bool{
		"status": true, "repository_list": true,
		"read_file": true, "repository_github": true,
		"workspace_open": true, "workspace_close": true,
		"skill_read": true,
		// Reading what is scheduled is read-only, and it is the one thing a
		// heartbeat most plausibly needs: it shares a clock with those jobs
		// and should be able to say what else is due. The grant is scoped to
		// the schedule tool's list action: create and cancel stay off, because
		// an unprompted turn must not change what runs later.
		"schedule:list": true,
		// The weather takes no arguments, so a call carries nothing a model
		// chose to the outside; and a morning check-in warning about rain is
		// one of the most useful things an unprompted turn can say.
		"weather": true,
		// Searching the owner's own past conversation and reading the clock
		// carry nothing to the outside, and they are what lets an unprompted
		// turn avoid repeating what it already said.
		"recall_conversation": true, "current_time": true,
	}}
}

// ScheduledTools is the read-only floor plus what a recurring schedule needs
// to stay fresh: looking back at what earlier runs said, and appending a note
// for the next one. memory is granted as "add" alone, so a scheduled turn can
// add an entry to the calling account's own USER.md, MEMORY.md or WATCH.md,
// documents only that account reads and can correct, and cannot replace,
// remove or rewrite SOUL.md. A heartbeat does not get it: it already has
// heartbeat_respond for its watch list, and runs far too often to be curating.
func ScheduledTools() agent.RunOptions {
	options := ReadOnlyTools()
	options.AllowedTools["memory:add"] = true
	options.AllowedTools[services.ScheduleDeliverToolName] = true
	return options
}

// HeartbeatTools is the read-only floor plus the heartbeat's own reply
// channel. heartbeat_respond stays out of ReadOnlyTools because a scheduled
// turn has no beat to end and must always deliver.
func HeartbeatTools() agent.RunOptions {
	options := ReadOnlyTools()
	options.AllowedTools[services.HeartbeatRespondToolName] = true
	return options
}

// silentReply reports whether a heartbeat reply amounts to "nothing to say".
//
// A strict equality check is not enough: models reliably append a pleasantry
// to a sentinel, and "HEARTBEAT_OK -- all quiet!" on the owner's phone is the
// exact notification the heartbeat exists to avoid. So the token is
// recognised when it leads or trails the reply, stripped, and the reply
// dropped when what remains is short enough to be a pleasantry. The leniency
// only applies once the model has already declared nothing to report, so it
// cannot swallow a genuine short alert.
func silentReply(content string) bool {
	const pleasantryLimit = 300
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return true
	}
	for _, sentinel := range agent.HeartbeatSentinels {
		remainder, found := strings.CutPrefix(trimmed, sentinel)
		if !found {
			remainder, found = strings.CutSuffix(trimmed, sentinel)
		}
		if found && len(strings.TrimSpace(remainder)) <= pleasantryLimit {
			return true
		}
	}
	return false
}
