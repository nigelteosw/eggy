// The settings panel: one read and one write per config section, plus the raw
// editor that is the repair path when a section form cannot express the fix.
// Every write lands in internal/config under the same lock and validation the
// chat surface uses -- these are a view onto that authority, never a second one.
package panel

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/nigelteosw/eggy/internal/config"
)

// rawConfigGetRoute hands back config.yaml as the owner wrote it, comments and
// all. Shared by safe mode and the running panel: safe mode is where it began,
// but reaching it only by breaking Eggy first meant the file was uneditable
// from a browser in every case except the emergency.
func rawConfigGetRoute(configPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		body, err := config.ReadConfigText(configPath)
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}
}

// rawConfigSetRoute replaces config.yaml, but only with a body LoadConfig has
// already accepted, so neither surface can write a config that would not
// start. repaired may be nil: safe mode uses it to hand control back to the
// supervisor, while the running daemon has nothing to retry -- a live process
// picks the new file up on its next restart, which is the owner's call and
// which /restart in chat performs.
func rawConfigSetRoute(configPath string, getenv func(string) string, repaired func()) http.HandlerFunc {
	if getenv == nil {
		getenv = os.Getenv
	}
	return func(w http.ResponseWriter, r *http.Request) {
		// The file is small by construction and the writer is the
		// authenticated owner, but the cap keeps a stuck or hostile client
		// from filling the volume.
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeWebError(w, http.StatusBadRequest, "could not read request body")
			return
		}
		if err := config.ReplaceConfig(configPath, body, getenv); err != nil {
			// A rejected config is never written: the owner still has the file
			// they had, plus the reason this one would not have started.
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		if repaired != nil {
			repaired()
			writeWebResult(w, webResult{State: webSuccess, Title: "Config saved.", Detail: "Eggy is starting up again. Reload in a few seconds."})
			return
		}
		writeWebResult(w, webResult{State: webSuccess, Title: "Config saved.", Detail: restartToApply})
	}
}

// configuredTheme reads the theme for the probe above. A config it cannot
// read falls back to the default rather than failing the probe: the mode is
// the load-bearing half of that response, and refusing to report it because a
// cosmetic preference was unreadable would blank the whole panel.
func configuredTheme(configPath string) func() string {
	return func() string {
		cfg, err := config.LoadDocument(configPath)
		if err != nil {
			return config.ThemeSystem
		}
		return cfg.Appearance.ResolvedTheme()
	}
}

// webConfigGetRoute serves one settings card's saved state.
func webConfigGetRoute(configPath string, section configSection, webConfig WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		cfg, err := config.LoadDocument(configPath)
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeWebResult(w, section.read(cfg, webConfig))
	}
}

// GoogleProductActions is one product's surface as the panel needs it: every
// action it accepts, and the subset that writes. The second is what the form
// pre-selects, so an owner opening the card sees the default they already have
// rather than an empty grid that would gate nothing if they saved it.
type GoogleProductActions struct {
	Actions   []string
	Mutations []string
}

// googleApprovalFields describes the gate to the form.
//
// require_approval_mode distinguishes the two states that look alike and are
// not: "default" means no key is stored and each tool's own classification
// decides -- including actions added by a later version -- while "custom"
// means the stored list is the whole of it, and an empty custom list gates
// nothing at all.
func googleApprovalFields(cfg config.Config, catalog map[string]GoogleProductActions) []webField {
	mode, stored := "default", []string(nil)
	if cfg.Google.RequireApproval != nil {
		mode, stored = "custom", *cfg.Google.RequireApproval
	}
	fields := []webField{
		{Label: "require_approval_mode", Value: mode},
		{Label: "require_approval", Value: strings.Join(stored, ",")},
	}
	for _, product := range slices.Sorted(maps.Keys(catalog)) {
		fields = append(fields,
			webField{Label: "actions." + product, Value: strings.Join(catalog[product].Actions, ",")},
			webField{Label: "mutations." + product, Value: strings.Join(catalog[product].Mutations, ",")},
		)
	}
	return fields
}

// checkGoogleApprovals refuses an entry the adapter would refuse at startup,
// while the existing config is still in place. The panel builds its checkboxes
// from the same catalog, so this is unreachable through the form itself -- it
// is here for anything else that can POST.
func checkGoogleApprovals(entries []string, catalog map[string]GoogleProductActions) error {
	for _, entry := range entries {
		product, action, qualified := strings.Cut(entry, ".")
		known, exists := catalog[product]
		if !exists {
			return fmt.Errorf("%q names no Google product", entry)
		}
		if !qualified {
			return fmt.Errorf("%q must name an action, as in %q, or %q for all of them", entry, product+".<action>", product+".*")
		}
		if action != "*" && !slices.Contains(known.Actions, action) {
			return fmt.Errorf("%q: %s has no action %q", entry, product, action)
		}
	}
	return nil
}

// webConfigSetRoute saves one settings card. Every refusal, a malformed
// field or a config the change would break, is the owner's to fix, so all
// are 400.
func webConfigSetRoute(configPath, name string, section configSection, webConfig WebUIConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var named map[string]string
		if err := decodeJSONBody(w, r, &named); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		title, err := section.write(configPath, named, webConfig)
		if err != nil {
			writeWebError(w, http.StatusBadRequest, err.Error())
			return
		}
		// Appearance is the one section a restart does not gate: nothing in the
		// running process reads it, so the page the owner is looking at has
		// already applied it by the time this response lands.
		detail := restartToApply
		if name == "appearance" {
			detail = ""
		}
		writeWebResult(w, webResult{State: webSuccess, Title: title, Detail: detail})
	}
}

// agentSkillPairs renders skill toggles as "name=true,name=false" for the
// form, in the fixed order the config package lists them.
func agentSkillPairs(skills map[string]bool) string {
	var pairs []string
	for _, name := range config.AgentRunnerSkills {
		on, ok := skills[name]
		if !ok {
			on = true
		}
		pairs = append(pairs, name+"="+strconv.FormatBool(on))
	}
	return strings.Join(pairs, ",")
}

// parseAgentSkillPairs reads the form's "name=true,name=false" back. Anything
// it does not recognise is kept, so config validation refuses an unknown skill
// by name rather than this layer dropping it silently.
func parseAgentSkillPairs(raw string) map[string]bool {
	skills := map[string]bool{}
	for _, pair := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if !ok || name == "" {
			continue
		}
		skills[name] = value == "true"
	}
	return skills
}
