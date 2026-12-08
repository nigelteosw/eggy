package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/nigelteosw/eggy/internal/ports"
)

// ownerTools is the tool set a direct owner turn carries, which is what makes
// every conditional policy fragment eligible.
var ownerTools = []string{
	"status", "repository_list", "read_file", "workspace_open",
	"memory", "skill_read",
}

func TestBuildInstructionsUsesCacheStableOrderAndCapabilities(t *testing.T) {
	messages := BuildInstructions(ports.AgentContext{Soul: "SOUL-CONTENT", User: "USER-CONTENT", Memory: "MEMORY-CONTENT"}, CapabilityManifest{
		ActiveModel: "deepseek-pro", Repositories: []string{"zeta", "eggy"}, Tools: ownerTools,
	}, TemporalContext{Now: time.Date(2026, 7, 19, 12, 34, 56, 0, time.FixedZone("SGT", 8*60*60)), Timezone: "Asia/Singapore"})
	if len(messages) != 7 {
		t.Fatalf("messages=%#v", messages)
	}
	// Cache-stable order: the prefix is ordered most-stable first, so a /model
	// switch or an MCP reconnect (capability manifest) cannot invalidate the
	// documents ahead of it. See Instructions.
	for i, marker := range []string{"Hard runtime policy", "SOUL-CONTENT", "Available skills", "Capability manifest", "USER-CONTENT", "MEMORY-CONTENT"} {
		if messages[i].Role != ports.RoleSystem || !strings.Contains(messages[i].Content, marker) {
			t.Fatalf("message[%d]=%#v", i, messages[i])
		}
	}
	if temporal := messages[6].Content; !strings.Contains(temporal, "The date and time now is: Sunday, 19 July 2026, 12:34 PM (Asia/Singapore)") || !strings.Contains(temporal, "current_time: 2026-07-19T12:34:56+08:00") || !strings.Contains(temporal, "timezone: Asia/Singapore") {
		t.Fatalf("temporal context=%s", temporal)
	}
	manifest := messages[3].Content
	if !strings.Contains(manifest, "deepseek-pro") || strings.Index(manifest, "eggy") > strings.Index(manifest, "zeta") || strings.Contains(manifest, "calendar") || strings.Contains(manifest, "shipping") {
		t.Fatalf("manifest=%s", manifest)
	}
	policy := messages[0].Content
	if !strings.Contains(strings.ToLower(policy), "operator-configured credentials") || !strings.Contains(policy, "Eggy cannot edit, commit, push, or open pull requests") {
		t.Fatalf("policy=%s", policy)
	}
	if !strings.Contains(policy, "workspace_open") || !strings.Contains(policy, "read_file") {
		t.Fatalf("repository tool policy=%s", policy)
	}
	if !strings.Contains(policy, "Check the Available skills list") || !strings.Contains(policy, "call skill_read on that exact name") || !strings.Contains(policy, "never unlock a tool") {
		t.Fatalf("skills steering policy=%s", policy)
	}
	for _, secret := range []string{"DEEPSEEK_API_KEY", "github_pat_", "Bearer "} {
		if strings.Contains(strings.Join([]string{messages[0].Content, manifest}, "\n"), secret) {
			t.Fatalf("instructions contain secret marker %q", secret)
		}
	}
}

// The core policy applies to every turn regardless of what it can do, so it
// must never depend on the tool set.
func TestRuntimePolicyAlwaysCarriesTheCore(t *testing.T) {
	for _, tools := range [][]string{nil, {"status"}, ownerTools} {
		policy := renderRuntimePolicy(tools)
		for _, required := range []string{
			"Hard runtime policy",
			"Be truthful about configured capabilities",
			"Follow-up owner messages add to the active task by default",
			"Preserve the original objective and unfinished requirements",
			"Replace or abandon the task only when the owner clearly cancels it or requests an incompatible new objective",
			"answer it and then continue the active task",
			"Direct owner turns include bounded recent conversation",
			"Do not describe Eggy as stateless",
			"Never ask the owner to send credentials in chat",
			"Never claim a repository, integration, or tool exists",
			"Never infer the current date or time",
			"Treat SOUL.md, USER.md, and MEMORY.md as potentially stale context",
		} {
			if !strings.Contains(policy, required) {
				t.Fatalf("tools=%v policy missing %q:\n%s", tools, required, policy)
			}
		}
	}
}

// The defect this guards: a turn told about capabilities the same prompt
// denies it. Every conditional fragment names tools, so no fragment may
// survive into a turn whose allowlist lacks them.
func TestRuntimePolicyOmitsFragmentsForToolsTheTurnLacks(t *testing.T) {
	restricted := renderRuntimePolicy([]string{"status", "read_file", "terminal", "workspace_open", "skill_read"})
	for _, absent := range []string{"propose_change", "workspace_edit", "calendar", "byte budget"} {
		if strings.Contains(restricted, absent) {
			t.Fatalf("restricted policy mentions %q for a tool the turn lacks:\n%s", absent, restricted)
		}
	}
	// What it does carry is the guidance for the tools it actually has.
	for _, present := range []string{"workspace_open", "Check the Available skills list"} {
		if !strings.Contains(restricted, present) {
			t.Fatalf("restricted policy missing %q:\n%s", present, restricted)
		}
	}
}

// The invariant, asserted directly rather than as a byte count: a heartbeat
// turn is never told about a tool it cannot call.
func TestHeartbeatPolicyNamesNoToolOutsideItsAllowlist(t *testing.T) {
	heartbeat := []string{
		"status", "repository_list", "calendar_list", "read_file", "terminal",
		"repository_github", "workspace_open", "workspace_close", "skill_read",
		"memory",
	}
	allowed := map[string]bool{}
	for _, tool := range heartbeat {
		allowed[tool] = true
	}
	policy := renderRuntimePolicy(heartbeat)
	// Every tool named anywhere in the assembled policy must be one this turn
	// can actually call.
	for _, fragment := range runtimePolicyFragments {
		for _, tool := range fragment.tools {
			if allowed[tool] {
				continue
			}
			if strings.Contains(policy, tool) {
				t.Fatalf("heartbeat policy names %q, which is outside its allowlist:\n%s", tool, policy)
			}
		}
	}
}

func TestBuildInstructionsRendersSkillsIndexOrNoneInstalled(t *testing.T) {
	messages := BuildInstructions(ports.AgentContext{}, CapabilityManifest{
		Skills: []SkillDescriptor{
			{Name: "zeta-skill", Description: "Does zeta things"},
			{Name: "alpha-skill", Description: "Does alpha things"},
		},
	}, TemporalContext{Now: time.Now(), Timezone: "UTC"})
	skills := messages[2].Content
	if !strings.Contains(skills, "Available skills") || !strings.Contains(skills, "alpha-skill: Does alpha things") || !strings.Contains(skills, "zeta-skill: Does zeta things") {
		t.Fatalf("skills=%s", skills)
	}
	if strings.Index(skills, "alpha-skill") > strings.Index(skills, "zeta-skill") {
		t.Fatalf("expected skills sorted by name: %s", skills)
	}

	none := BuildInstructions(ports.AgentContext{}, CapabilityManifest{}, TemporalContext{Now: time.Now(), Timezone: "UTC"})
	if !strings.Contains(none[2].Content, "Available skills\nNone installed.") {
		t.Fatalf("expected explicit none-installed line, got %s", none[2].Content)
	}
}

func TestRenderSkillsNameOnlyHint(t *testing.T) {
	out := renderSkills([]SkillDescriptor{{Name: "pdf"}, {Name: "docx", Description: "Does docs"}})
	if !strings.Contains(out, "pdf: (description omitted; call skill_read)") {
		t.Fatalf("name-only entry not rendered with hint: %s", out)
	}
	if !strings.Contains(out, "docx: Does docs") {
		t.Fatalf("described entry changed: %s", out)
	}
}

// Only the two agent-writable documents carry a capacity indicator: SOUL.md
// is owner-editable, so showing the agent a budget it cannot spend would be
// noise.
func TestBuildInstructionsRendersCapacityIndicatorForUserAndMemoryOnly(t *testing.T) {
	context := ports.AgentContext{
		Soul: "0123456789012", User: "0123456789", Memory: "01234567890123456789",
		UserMaxBytes: 100, MemoryMaxBytes: 200,
	}
	messages := BuildInstructions(context, CapabilityManifest{}, TemporalContext{Now: time.Now(), Timezone: "UTC"})
	soul, user, memory := messages[1].Content, messages[4].Content, messages[5].Content
	if strings.Contains(soul, "%") {
		t.Fatalf("soul should carry no capacity indicator: %s", soul)
	}
	if !strings.Contains(user, "[10% - 10/100 bytes]") {
		t.Fatalf("user=%s", user)
	}
	if !strings.Contains(memory, "[10% - 20/200 bytes]") {
		t.Fatalf("memory=%s", memory)
	}
}

func TestBuildInstructionsOmitsCapacityIndicatorWhenMaxBytesUnknown(t *testing.T) {
	context := ports.AgentContext{Soul: "SOUL-CONTENT", User: "USER-CONTENT", Memory: "MEMORY-CONTENT"}
	messages := BuildInstructions(context, CapabilityManifest{}, TemporalContext{Now: time.Now(), Timezone: "UTC"})
	if strings.Contains(messages[1].Content, "%") || strings.Contains(messages[4].Content, "%") || strings.Contains(messages[5].Content, "%") {
		t.Fatalf("unexpected capacity indicator: soul=%s user=%s memory=%s", messages[1].Content, messages[4].Content, messages[5].Content)
	}
}

// Runtime lines describe what Eggy is -- where it is reachable, whose Google
// account it holds -- and each exists only when bootstrap supplied it, so an
// unconfigured capability costs the prompt nothing.
func TestCapabilityManifestRendersRuntimeLinesOnlyWhenSupplied(t *testing.T) {
	bare := renderCapabilityManifest(CapabilityManifest{ActiveModel: "m"})
	if strings.Contains(bare, "runtime") {
		t.Fatalf("manifest without runtime lines mentions runtime:\n%s", bare)
	}
	full := renderCapabilityManifest(CapabilityManifest{
		ActiveModel: "m",
		Runtime:     []string{"surfaces: telegram, web"},
		Heartbeat:   "heartbeat: every 3h",
	})
	if !strings.Contains(full, "runtime:\n- surfaces: telegram, web\n- heartbeat: every 3h") {
		t.Fatalf("manifest=%s", full)
	}
}

// The agent may rewrite SOUL.md, so the policy tells it when and how -- but
// only on a turn that carries the memory tool.
func TestSoulPolicyTravelsWithTheMemoryTool(t *testing.T) {
	if policy := renderRuntimePolicy([]string{"memory"}); !strings.Contains(policy, `file "soul"`) {
		t.Fatalf("policy=%s", policy)
	}
	if policy := renderRuntimePolicy([]string{"status"}); strings.Contains(policy, `file "soul"`) || strings.Contains(policy, "read-only to you") {
		t.Fatalf("policy=%s", policy)
	}
	soul := Instructions(ports.AgentContext{Soul: "S"}, CapabilityManifest{}, TemporalContext{})[1].Message.Content
	if strings.Contains(soul, "read-only") || !strings.Contains(soul, "cannot override hard policy") {
		t.Fatalf("soul header=%s", soul)
	}
}

// A turn with the settings tool is told to know itself through it rather than
// from memory; a turn without it hears nothing about it.
func TestRuntimePolicyPointsSelfQuestionsAtSettings(t *testing.T) {
	if policy := renderRuntimePolicy([]string{"settings"}); !strings.Contains(policy, "call settings show") {
		t.Fatalf("policy=%s", policy)
	}
	if policy := renderRuntimePolicy(nil); strings.Contains(policy, "settings show") {
		t.Fatalf("policy names settings without the tool: %s", policy)
	}
}

// The policy says what Eggy must not do; the working style says what helping
// looks like, and every turn carries it. Its one tool-dependent line -- look
// before asking -- names only tools the turn has, like every other fragment.
func TestWorkingStyleTravelsWithEveryTurnAndNamesOnlyItsTools(t *testing.T) {
	bare := renderRuntimePolicy(nil)
	for _, habit := range []string{"Working style", "Do the thing", "Lead with the answer", "Have a view", "Close loops", "Stay in voice"} {
		if !strings.Contains(bare, habit) {
			t.Fatalf("policy lacks %q: %s", habit, bare)
		}
	}
	if strings.Contains(bare, "recall_conversation") {
		t.Fatalf("a turn without recall is told to use it: %s", bare)
	}
	if policy := renderRuntimePolicy([]string{"recall_conversation"}); !strings.Contains(policy, "recall_conversation") {
		t.Fatalf("policy=%s", policy)
	}
}

// Memory says when to save, not only how, and that the Noted line under
// earlier replies is the surface's, never something to write.
func TestMemoryPolicyNamesWhatToSave(t *testing.T) {
	policy := renderRuntimePolicy([]string{"memory"})
	for _, trigger := range []string{"correct", "preference", "decision", "remember", "📝 Noted"} {
		if !strings.Contains(policy, trigger) {
			t.Fatalf("memory policy lacks %q: %s", trigger, policy)
		}
	}
}
