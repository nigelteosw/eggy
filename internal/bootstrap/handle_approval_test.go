package bootstrap

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/core/events"
	"github.com/nigelteosw/eggy/internal/core/services"
)

func TestHandleApprovalEditsRejectionMessageInPlace(t *testing.T) {
	cfg := appTestConfig(t.TempDir())
	var editRequests []map[string]any
	var answerRequests []map[string]any
	var sendMessageCount int
	client := &http.Client{Transport: appRoundTrip(func(request *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(request.URL.Path, "editMessageText"):
			var payload map[string]any
			body, _ := io.ReadAll(request.Body)
			_ = json.Unmarshal(body, &payload)
			editRequests = append(editRequests, payload)
			return appJSON(200, `{"ok":true,"result":{}}`), nil
		case strings.Contains(request.URL.Path, "answerCallbackQuery"):
			var payload map[string]any
			body, _ := io.ReadAll(request.Body)
			_ = json.Unmarshal(body, &payload)
			answerRequests = append(answerRequests, payload)
			return appJSON(200, `{"ok":true,"result":true}`), nil
		case strings.Contains(request.URL.Path, "sendMessage"):
			sendMessageCount++
			return appJSON(200, `{"ok":true,"result":{}}`), nil
		default:
			return appJSON(200, `{"ok":true,"result":true}`), nil
		}
	})}
	app, err := NewApp(cfg, appTestSecrets("deepseek"), AppOptions{HTTPClient: client, TelegramBaseURL: "https://telegram.test", ProviderBaseURLs: map[string]string{"deepseek": "https://deepseek.test"}})
	if err != nil {
		t.Fatal(err)
	}
	approval, err := app.approvals.Request(ownerCtx(), approvals.Action("test_action"), map[string]string{"id": "evt-1"}, "Run action")
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(events.ApprovalDecision{ApprovalID: approval.ID, Approved: false, MessageID: "777"})
	if err := app.HandleEvent(ownerCtx(), events.Event{ID: "decision-1", Type: events.TypeApproval, Owner: "42", Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if len(answerRequests) != 0 {
		t.Fatalf("acking a tapped button belongs to the Telegram webhook handler, not the approval path: %#v", answerRequests)
	}
	if len(editRequests) != 1 || editRequests[0]["chat_id"] != "42" || editRequests[0]["message_id"] != "777" {
		t.Fatalf("edit=%#v", editRequests)
	}
	if sendMessageCount != 0 {
		t.Fatalf("expected no fallback sendMessage, got %d", sendMessageCount)
	}
}

func TestHandleApprovalFallsBackToNewMessageWhenEditFails(t *testing.T) {
	cfg := appTestConfig(t.TempDir())
	var delivered []byte
	client := &http.Client{Transport: appRoundTrip(func(request *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(request.URL.Path, "editMessageText"):
			return appJSON(200, `{"ok":false,"description":"Bad Request: message to edit not found"}`), nil
		case strings.Contains(request.URL.Path, "sendMessage"):
			delivered, _ = io.ReadAll(request.Body)
			return appJSON(200, `{"ok":true,"result":{}}`), nil
		default:
			return appJSON(200, `{"ok":true,"result":true}`), nil
		}
	})}
	app, err := NewApp(cfg, appTestSecrets("deepseek"), AppOptions{HTTPClient: client, TelegramBaseURL: "https://telegram.test", ProviderBaseURLs: map[string]string{"deepseek": "https://deepseek.test"}})
	if err != nil {
		t.Fatal(err)
	}
	approval, err := app.approvals.Request(ownerCtx(), approvals.Action("test_action"), map[string]string{"id": "evt-1"}, "Run action")
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(events.ApprovalDecision{ApprovalID: approval.ID, Approved: false, MessageID: "777"})
	if err := app.HandleEvent(ownerCtx(), events.Event{ID: "decision-1", Type: events.TypeApproval, Owner: "42", Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(delivered), "Action rejected.") {
		t.Fatalf("expected fallback delivery of rejection message, got %q", delivered)
	}
}

// TestHandleApprovalDeliversFailureMessageWhenExecutionFails covers the gap
// that made a failed approve tap look identical to a broken button: before
// this, handleApproval returned any Decide/executor-lookup/ExecuteApproved
// error straight to Run's event-loop goroutine, which only logs it -- the
// owner who tapped Approve saw nothing at all, with no way to tell a bug
// apart from an ordinary provider failure (e.g. an expired OAuth token).
// Approving an action with no executor registered reproduces that "unknown
// approval action" failure path and asserts it now reaches the owner.
func TestHandleApprovalDeliversFailureMessageWhenExecutionFails(t *testing.T) {
	cfg := appTestConfig(t.TempDir())
	var delivered []byte
	client := &http.Client{Transport: appRoundTrip(func(request *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(request.URL.Path, "editMessageText"):
			var payload map[string]any
			body, _ := io.ReadAll(request.Body)
			_ = json.Unmarshal(body, &payload)
			delivered, _ = json.Marshal(payload)
			return appJSON(200, `{"ok":true,"result":{}}`), nil
		default:
			return appJSON(200, `{"ok":true,"result":true}`), nil
		}
	})}
	app, err := NewApp(cfg, appTestSecrets("deepseek"), AppOptions{HTTPClient: client, TelegramBaseURL: "https://telegram.test", ProviderBaseURLs: map[string]string{"deepseek": "https://deepseek.test"}})
	if err != nil {
		t.Fatal(err)
	}
	approval, err := app.approvals.Request(ownerCtx(), approvals.Action("test_action"), map[string]string{"id": "evt-1"}, "Run action")
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(events.ApprovalDecision{ApprovalID: approval.ID, Approved: true, MessageID: "777"})
	if err := app.HandleEvent(ownerCtx(), events.Event{ID: "decision-1", Type: events.TypeApproval, Owner: "42", Payload: payload}); err == nil {
		t.Fatal("expected HandleEvent to still surface the underlying error")
	}
	if !strings.Contains(string(delivered), "Action failed") {
		t.Fatalf("expected a delivered failure message, got %q", delivered)
	}
}

// A turn that asked for two approvals resumes once, after the second is
// decided, and the model is told how each one ended: the outcome used to stop
// at the card, and the model's next words about the action were a guess.
func TestApprovalsResumeTheirTurnOnceAllAreSettled(t *testing.T) {
	cfg := appTestConfig(t.TempDir())
	var modelBodies []string
	var sent []string
	client := &http.Client{Transport: appRoundTrip(func(request *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(request.Body)
		switch {
		case request.URL.Host == "deepseek.test":
			modelBodies = append(modelBodies, string(body))
			return appJSON(200, `{"choices":[{"message":{"role":"assistant","content":"Neither flight was added."}}]}`), nil
		case strings.Contains(request.URL.Path, "sendMessage"):
			sent = append(sent, string(body))
			return appJSON(200, `{"ok":true,"result":{"message_id":1}}`), nil
		default:
			return appJSON(200, `{"ok":true,"result":true}`), nil
		}
	})}
	app, err := NewApp(cfg, appTestSecrets("deepseek"), AppOptions{HTTPClient: client, TelegramBaseURL: "https://telegram.test", ProviderBaseURLs: map[string]string{"deepseek": "https://deepseek.test"}})
	if err != nil {
		t.Fatal(err)
	}
	turn := services.WithTurnID(ownerCtx(), "turn-1")
	var ids []string
	for _, summary := range []string{"Add the outbound flight", "Add the return flight"} {
		approval, err := app.approvals.Request(turn, approvals.Action("test_action"), map[string]string{"what": summary}, summary)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, approval.ID)
	}
	decide := func(i int) {
		payload, _ := json.Marshal(events.ApprovalDecision{ApprovalID: ids[i], Approved: false, MessageID: "77"})
		if err := app.HandleEvent(ownerCtx(), events.Event{ID: "decision-" + ids[i], Type: events.TypeApproval, Owner: "42", Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	decide(0)
	if len(modelBodies) != 0 {
		t.Fatalf("resumed with an approval still waiting: %d model calls", len(modelBodies))
	}
	decide(1)
	if len(modelBodies) != 1 {
		t.Fatalf("model calls=%d, want one resume", len(modelBodies))
	}
	for _, want := range []string{"Add the outbound flight: declined by the owner", "Add the return flight: declined by the owner"} {
		if !strings.Contains(modelBodies[0], want) {
			t.Fatalf("resume missing %q: %s", want, modelBodies[0])
		}
	}
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "Neither flight was added.") {
		t.Fatalf("resumed reply not delivered: %v", sent)
	}
}
