package panel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/ports"
)

// marketplaceRequestMaxBytes caps a marketplace request body. A reviewed plan
// is the largest thing a request carries, and it is never near this bound.
const marketplaceRequestMaxBytes = 64 << 10

// ErrMarketplaceDigest means the content changed since the owner reviewed it.
var ErrMarketplaceDigest = errors.New("the content changed since you reviewed it; review again")

// ErrMarketplaceArchive means a download broke an archive rule and was refused.
var ErrMarketplaceArchive = errors.New("the download was refused")

// MarketplaceConflictError lists the names that would overwrite something the
// install does not own, so the review can ask for a rename.
type MarketplaceConflictError struct {
	Conflicts []string
}

func (e MarketplaceConflictError) Error() string {
	return "rename the conflicting skills before installing"
}

// MarketplaceRateLimitError reports that GitHub is rate-limiting this deployment.
type MarketplaceRateLimitError struct {
	Reset time.Time
}

func (e MarketplaceRateLimitError) Error() string {
	return "GitHub rate limit reached"
}

// MarketplaceService is the marketplace extension as the panel sees it. The
// panel declares these types itself and never imports the extension; bootstrap
// converts between them.
type MarketplaceService interface {
	Sources(ctx context.Context) ([]MarketplaceSourceStatus, error)
	Items(ctx context.Context, source string) ([]MarketplaceItem, error)
	Plan(ctx context.Context, req MarketplacePlanRequest) (MarketplacePlan, error)
	Install(ctx context.Context, req MarketplaceApproval) (MarketplaceInstall, error)
	Installs(ctx context.Context) ([]MarketplaceInstallStatus, error)
	Check(ctx context.Context, id string) (MarketplaceInstallStatus, MarketplacePlan, error)
	Update(ctx context.Context, id string, req MarketplaceApproval, replaceEdited []string) (MarketplaceInstall, error)
	SetDisabled(ctx context.Context, id string, disabled bool) error
	Remove(ctx context.Context, id string, deleteEdited []MarketplaceFileRef) error
	// OwnerOf names the install that brought an MCP server, or "" for one the
	// owner added by hand, for the Connectors list.
	OwnerOf(mcpServer string) string
}

type MarketplaceSourceStatus struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Repo  string `json:"repo"`
	Path  string `json:"path,omitempty"`
	Ref   string `json:"ref,omitempty"`
	SHA   string `json:"sha,omitempty"`
	Error string `json:"error,omitempty"`
}

type MarketplaceItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	Unsupported string `json:"unsupported,omitempty"`
}

type MarketplacePlanRequest struct {
	Source    string            `json:"source"`
	Item      string            `json:"item"`
	Renames   map[string]string `json:"renames,omitempty"`
	InstallID string            `json:"install_id,omitempty"`
}

// MarketplaceApproval is a plan the owner reviewed, with the commit and digest
// it was shown. The install proceeds only if the rebuilt plan matches.
type MarketplaceApproval struct {
	MarketplacePlanRequest
	SHA    string `json:"sha"`
	Digest string `json:"digest"`
}

type MarketplacePlanSkill struct {
	Name         string            `json:"name"`
	UpstreamName string            `json:"upstream_name"`
	Description  string            `json:"description"`
	Body         string            `json:"body"`
	Contents     map[string]string `json:"contents,omitempty"`
	Files        []string          `json:"files"`
	Warnings     []string          `json:"warnings,omitempty"`
}

type MarketplacePlanMCP struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type MarketplacePlanSkipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type MarketplacePlan struct {
	CatalogSHA string                   `json:"catalog_sha"`
	Source     string                   `json:"source"`
	Repo       string                   `json:"repo"`
	SHA        string                   `json:"sha"`
	Item       string                   `json:"item"`
	Digest     string                   `json:"digest"`
	Skills     []MarketplacePlanSkill   `json:"skills"`
	MCP        []MarketplacePlanMCP     `json:"mcp"`
	Skipped    []MarketplacePlanSkipped `json:"skipped"`
	Conflicts  []string                 `json:"conflicts"`
	IndexBytes int                      `json:"index_bytes"`
}

type MarketplaceFileRef struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

type MarketplaceInstall struct {
	ID          string               `json:"id"`
	Source      string               `json:"source"`
	Repo        string               `json:"repo"`
	Item        string               `json:"item"`
	CommitSHA   string               `json:"commit_sha"`
	InstalledBy string               `json:"installed_by"`
	InstalledAt time.Time            `json:"installed_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
	Disabled    bool                 `json:"disabled"`
	Files       []MarketplaceFileRef `json:"files"`
}

type MarketplaceInstallStatus struct {
	Install MarketplaceInstall   `json:"install"`
	Status  string               `json:"status"`
	Edited  []MarketplaceFileRef `json:"edited"`
}

// marketplaceSourceJSON is one configured source, as the settings card edits it.
type marketplaceSourceJSON struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Repo string `json:"repo"`
	Path string `json:"path,omitempty"`
	Ref  string `json:"ref,omitempty"`
}

// The sources live under their own path: /api/config/marketplace itself is the
// generic settings section (marketplace.enabled), registered whether or not the
// extension is running, and two handlers on one pattern panic at boot.
func registerMarketplaceRoutes(mount mounter, svc MarketplaceService, configPath string, accounts AccountDirectory) {
	mount("GET /api/config/marketplace/sources", admin, marketplaceSourcesGetRoute(configPath))
	mount("PUT /api/config/marketplace/sources", admin, marketplaceSourcesSetRoute(configPath))
	mount("GET /api/marketplace/sources", personal, marketplaceSourcesRoute(svc))
	mount("GET /api/marketplace/items", personal, marketplaceItemsRoute(svc))
	mount("POST /api/marketplace/plan", personal, marketplacePlanRoute(svc))
	mount("POST /api/marketplace/installs", personal, marketplaceInstallRoute(svc, accounts))
	mount("GET /api/marketplace/installs", personal, marketplaceInstallsRoute(svc))
	mount("POST /api/marketplace/installs/{id}/check", personal, marketplaceCheckRoute(svc))
	mount("PUT /api/marketplace/installs/{id}", personal, marketplaceUpdateRoute(svc, accounts))
	mount("POST /api/marketplace/installs/{id}/disabled", personal, marketplaceDisabledRoute(svc, accounts))
	mount("DELETE /api/marketplace/installs/{id}", personal, marketplaceRemoveRoute(svc))
}

func marketplaceSourcesGetRoute(configPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sources, err := config.GetMarketplaceSources(configPath)
		if err != nil {
			writeWebError(w, http.StatusInternalServerError, "could not read the marketplace settings")
			return
		}
		out := make([]marketplaceSourceJSON, 0, len(sources))
		for _, s := range sources {
			out = append(out, marketplaceSourceJSON{Name: s.Name, Kind: s.Kind, Repo: s.Repo, Path: s.Path, Ref: s.Ref})
		}
		writeJSON(w, map[string]any{"sources": out})
	}
}

func marketplaceSourcesSetRoute(configPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Sources []marketplaceSourceJSON `json:"sources"`
		}
		if err := decodeMarketplaceBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		sources := make([]config.MarketplaceSource, 0, len(body.Sources))
		for _, s := range body.Sources {
			sources = append(sources, config.MarketplaceSource{Name: s.Name, Kind: s.Kind, Repo: s.Repo, Path: s.Path, Ref: s.Ref})
		}
		// Sources only: enabled is left to the locked write, never read here.
		if err := config.SetMarketplaceSources(configPath, sources); err != nil {
			writeConfigWriteError(w, err)
			return
		}
		writeJSON(w, map[string]any{"saved": true})
	}
}

func marketplaceSourcesRoute(svc MarketplaceService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := svc.Sources(r.Context())
		if err != nil {
			writeMarketplaceFailure(w, err)
			return
		}
		writeJSON(w, out)
	}
}

func marketplaceItemsRoute(svc MarketplaceService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := svc.Items(r.Context(), r.URL.Query().Get("source"))
		if err != nil {
			writeMarketplaceFailure(w, err)
			return
		}
		writeJSON(w, out)
	}
}

func marketplacePlanRoute(svc MarketplaceService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body MarketplacePlanRequest
		if err := decodeMarketplaceBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		plan, err := svc.Plan(r.Context(), body)
		if err != nil {
			writeMarketplaceFailure(w, err)
			return
		}
		writeJSON(w, plan)
	}
}

func marketplaceInstallRoute(svc MarketplaceService, accounts AccountDirectory) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body MarketplaceApproval
		if err := decodeMarketplaceBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		install, err := svc.Install(r.Context(), body)
		if err != nil {
			writeMarketplaceRefusal(w, err, accounts)
			return
		}
		writeJSON(w, install)
	}
}

func marketplaceInstallsRoute(svc MarketplaceService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := svc.Installs(r.Context())
		if err != nil {
			writeMarketplaceFailure(w, err)
			return
		}
		writeJSON(w, out)
	}
}

func marketplaceCheckRoute(svc MarketplaceService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status, plan, err := svc.Check(r.Context(), r.PathValue("id"))
		if err != nil {
			writeMarketplaceFailure(w, err)
			return
		}
		writeJSON(w, map[string]any{"status": status, "plan": plan})
	}
}

func marketplaceUpdateRoute(svc MarketplaceService, accounts AccountDirectory) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MarketplaceApproval
			ReplaceEdited []string `json:"replace_edited,omitempty"`
		}
		if err := decodeMarketplaceBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		install, err := svc.Update(r.Context(), r.PathValue("id"), body.MarketplaceApproval, body.ReplaceEdited)
		if err != nil {
			writeMarketplaceRefusal(w, err, accounts)
			return
		}
		writeJSON(w, install)
	}
}

func marketplaceDisabledRoute(svc MarketplaceService, accounts AccountDirectory) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Disabled bool `json:"disabled"`
		}
		if err := decodeMarketplaceBody(w, r, &body); err != nil {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if err := svc.SetDisabled(r.Context(), r.PathValue("id"), body.Disabled); err != nil {
			writeMarketplaceRefusal(w, err, accounts)
			return
		}
		writeJSON(w, map[string]any{"disabled": body.Disabled})
	}
}

func marketplaceRemoveRoute(svc MarketplaceService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DeleteEdited []MarketplaceFileRef `json:"delete_edited,omitempty"`
		}
		// A DELETE with no body is valid: it removes the install and keeps every edit.
		if err := decodeMarketplaceBody(w, r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeWebError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		id := r.PathValue("id")
		if err := svc.Remove(r.Context(), id, body.DeleteEdited); err != nil {
			writeMarketplaceFailure(w, err)
			return
		}
		writeJSON(w, map[string]any{"removed": id})
	}
}

func decodeMarketplaceBody(w http.ResponseWriter, r *http.Request, into any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, marketplaceRequestMaxBytes)).Decode(into)
}

// writeMarketplaceRefusal is writeMarketplaceFailure for the routes that can
// write an MCP server: a user's plan carrying one is refused with the admin
// refusal, naming who can install it.
func writeMarketplaceRefusal(w http.ResponseWriter, err error, accounts AccountDirectory) {
	if errors.Is(err, ports.ErrAdminOnly) {
		writeAdminOnly(w, accounts)
		return
	}
	writeMarketplaceFailure(w, err)
}

// writeMarketplaceFailure says whose fault a refusal was: a stale review or an
// occupied name is a conflict, a missing install is not found, and a rate limit
// is the service's, not the owner's.
func writeMarketplaceFailure(w http.ResponseWriter, err error) {
	var conflicts MarketplaceConflictError
	var rateLimit MarketplaceRateLimitError
	switch {
	case errors.Is(err, ErrMarketplaceDigest):
		writeWebError(w, http.StatusConflict, ErrMarketplaceDigest.Error())
	case errors.As(err, &conflicts):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": conflicts.Error(), "conflicts": conflicts.Conflicts})
	case errors.Is(err, ports.ErrMarketplaceInstallExists):
		writeWebError(w, http.StatusConflict, "already installed")
	case errors.Is(err, ports.ErrMarketplaceInstallNotFound):
		writeWebError(w, http.StatusNotFound, "install not found")
	case errors.As(err, &rateLimit):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": rateLimit.Error(), "reset": rateLimit.Reset})
	case errors.Is(err, ErrMarketplaceArchive):
		writeWebError(w, http.StatusUnprocessableEntity, ErrMarketplaceArchive.Error())
	default:
		writeWebError(w, http.StatusInternalServerError, "could not complete the marketplace request")
	}
}
