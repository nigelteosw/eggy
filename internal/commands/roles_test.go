package commands

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/core/destination"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/ports"
)

const refusal = "That needs an Eggy admin: Nigel."

func adminNigel() []string { return []string{"Nigel"} }

func userCtx() context.Context {
	return ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "7"})
}

func adminCtx() context.Context {
	return ports.WithPrincipal(context.Background(), ports.Principal{AccountID: "42", Admin: true})
}

// Every command in the table says whether it is admin-only, in so many words:
// a new command cannot ship without someone deciding. The check reads the
// source, because a missing field and an explicit false are the same value.
func TestEveryCommandDeclaresAdminOnly(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "help.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "telegramCommands" {
			return true
		}
		list := spec.Values[0].(*ast.CompositeLit)
		for _, element := range list.Elts {
			entry := element.(*ast.CompositeLit)
			declared, name := false, ""
			for _, field := range entry.Elts {
				kv, ok := field.(*ast.KeyValueExpr)
				if !ok {
					t.Fatalf("command entry %d is not keyed", len(names))
				}
				switch kv.Key.(*ast.Ident).Name {
				case "AdminOnly":
					declared = true
				case "Name":
					name = strings.Trim(kv.Value.(*ast.BasicLit).Value, `"`)
				}
			}
			if !declared {
				t.Errorf("command %q does not declare AdminOnly", name)
			}
			names = append(names, name)
		}
		return false
	})
	for _, required := range []string{"code", "restart", "mcp", "google", "model", "help"} {
		if !slices.Contains(names, required) {
			t.Errorf("command table lacks %q", required)
		}
	}
	if len(names) != len(telegramCommands) {
		t.Fatalf("parsed %d commands, table has %d", len(names), len(telegramCommands))
	}
}

// A user asking for an admin's command is told who can do it, and nothing
// runs.
func TestUserRefusedAdminCommands(t *testing.T) {
	service, path := modelBrowseService(t, openRouterCatalog(), []string{"fast"})
	restarter := &fakeRestarter{}
	code := &fakeCode{}
	service.Restarter, service.Code, service.AdminNames = restarter, code, adminNigel
	service.Getenv = func(key string) string {
		if key == "PORT" {
			return "8080"
		}
		return "test-key"
	}
	ctx := destination.With(userCtx(), destination.Destination{Kind: destination.Web})
	for _, input := range []string{
		"/restart", "/code run eggy fix it", "/code repos", "/mcp add tools url=https://tools.example.com/mcp",
		"/mcp remove tools", "/mcp login tools", "/model add sonnet openrouter anthropic/claude-sonnet-5",
		"/model remove fast", "/google set client_id=x products=gmail", "/google login", "/google logout",
	} {
		reply, handled, err := service.Execute(ctx, input)
		if err != nil || !handled || reply != refusal {
			t.Errorf("%s: reply=%q handled=%v err=%v", input, reply, handled, err)
		}
	}
	if restarter.restarts != 0 || len(code.started) != 0 {
		t.Fatalf("restarts=%d runs=%v", restarter.restarts, code.started)
	}
	raw, _ := os.ReadFile(path)
	before := string(raw)
	if strings.Contains(before, "sonnet") || strings.Contains(before, "tools.example.com") {
		t.Fatalf("a refused command wrote config:\n%s", before)
	}
	// What a user may run still runs.
	if reply, _, _ := service.Execute(ctx, "/mcp list"); reply == refusal {
		t.Fatal("/mcp list refused a user")
	}
	if reply, _, _ := service.Execute(ctx, "/model"); reply == refusal {
		t.Fatal("/model refused a user")
	}
	// An admin is not refused.
	admin := destination.With(adminCtx(), destination.Destination{Kind: destination.Web})
	if reply, _, _ := service.Execute(admin, "/restart"); reply == refusal || restarter.restarts != 1 {
		t.Fatalf("admin /restart = %q, restarts=%d", reply, restarter.restarts)
	}
}

// commands.Restart checks the principal itself, so /restart and the panel's
// POST /api/restart share one check, not just one function.
func TestRestartRefusesAUser(t *testing.T) {
	restarter := &fakeRestarter{}
	message, restarting := Restart(userCtx(), restarter, "", nil, adminNigel)
	if restarting || message != refusal || restarter.restarts != 0 {
		t.Fatalf("message=%q restarting=%v restarts=%d", message, restarting, restarter.restarts)
	}
	if _, restarting := Restart(adminCtx(), restarter, "", nil, adminNigel); !restarting || restarter.restarts != 1 {
		t.Fatal("an admin could not restart")
	}
}

// /help and the slash menu offer a user only what they can run.
func TestHelpListsOnlyWhatThePrincipalCanRun(t *testing.T) {
	service := New(Options{Code: &fakeCode{}, Restarter: &fakeRestarter{}, AdminNames: adminNigel})
	userHelp, _, _ := service.Execute(userCtx(), "/help admin")
	if strings.Contains(userHelp, "/restart") || strings.Contains(userHelp, "/code") {
		t.Fatalf("user /help admin lists admin commands: %q", userHelp)
	}
	adminHelp, _, _ := service.Execute(adminCtx(), "/help admin")
	if !strings.Contains(adminHelp, "/restart") || !strings.Contains(adminHelp, "/code") {
		t.Fatalf("admin /help admin = %q", adminHelp)
	}
	names := func(ctx context.Context) []string {
		var out []string
		for _, s := range service.Suggestions(ctx) {
			out = append(out, s.Name)
		}
		return out
	}
	user, admin := names(userCtx()), names(adminCtx())
	for _, adminOnly := range []string{"restart", "code"} {
		if slices.Contains(user, adminOnly) || !slices.Contains(admin, adminOnly) {
			t.Fatalf("%s: user=%v admin=%v", adminOnly, user, admin)
		}
	}
	if !slices.Contains(user, "mcp") || !slices.Contains(user, "model") {
		t.Fatalf("user menu lost commands they can run: %v", user)
	}
}

// countingRequester counts approvals raised.
type countingRequester struct{ requests int }

func (c *countingRequester) Request(context.Context, approvals.Action, any, string) (approvals.Approval, error) {
	c.requests++
	return approvals.Approval{ID: "a1"}, nil
}

type strictMode struct{}

func (strictMode) Mode(context.Context) (ports.ApprovalMode, error) { return ports.ModeStrict, nil }

// add_model and set_checkin_schedule write shared config, so a user is refused
// before an approval card is raised: nobody is asked for what they could not
// grant.
func TestSettingsToolRefusesUserBeforeApproval(t *testing.T) {
	service, _ := modelBrowseService(t, openRouterCatalog(), []string{"fast"})
	service.AdminNames = adminNigel
	requester := &countingRequester{}
	tool := service.SettingsTool()
	gated := services.NewApprovalGatedToolIf(tool, requester, strictMode{}, services.RuleFor(tool.Definition()))
	for _, call := range []string{
		`{"action":"add_model","alias":"sonnet","model":"anthropic/claude-sonnet-5"}`,
		`{"action":"set_checkin_schedule","interval":"2h"}`,
	} {
		if _, err := gated.Execute(userCtx(), json.RawMessage(call)); err == nil || err.Error() != refusal {
			t.Errorf("%s: err=%v", call, err)
		}
		if _, err := tool.Execute(userCtx(), json.RawMessage(call)); err == nil || err.Error() != refusal {
			t.Errorf("%s ungated: err=%v", call, err)
		}
	}
	if requester.requests != 0 {
		t.Fatalf("raised %d approvals for refused calls", requester.requests)
	}
	if _, err := gated.Execute(adminCtx(), json.RawMessage(`{"action":"set_checkin_schedule","interval":"2h"}`)); err != nil || requester.requests != 1 {
		t.Fatalf("admin call: err=%v requests=%d", err, requester.requests)
	}
}

// A plan carrying an MCP server is refused at /plugin approve for a user;
// one with skills alone installs.
func TestUserCannotApproveAPluginWithAnMCPServer(t *testing.T) {
	fake := &mcpMarketplace{}
	svc := New(Options{Marketplace: fake, AdminNames: adminNigel})
	ctx := pluginCtx(destination.Web, "alice")
	card, _, _ := svc.Execute(ctx, "/plugin install pdf")
	reply, _, _ := svc.Execute(ctx, "/plugin approve "+reviewCode(card))
	if reply != refusal || len(fake.installed) != 0 {
		t.Fatalf("reply=%q installed=%v", reply, fake.installed)
	}
}

type mcpMarketplace struct{ fakeMarketplace }

func (f *mcpMarketplace) Plan(ctx context.Context, source, item string) (MarketplacePlan, error) {
	plan, err := f.fakeMarketplace.Plan(ctx, source, item)
	plan.MCP = []struct{ Name, URL string }{{"tools", "https://tools.example.com/mcp"}}
	return plan, err
}
