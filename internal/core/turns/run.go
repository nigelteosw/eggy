package turns

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nigelteosw/eggy/internal/core/agent"
	"github.com/nigelteosw/eggy/internal/core/destination"
	"github.com/nigelteosw/eggy/internal/core/services"
	"github.com/nigelteosw/eggy/internal/ports"
)

// run is one turn, whatever kind. Everything above differs only in the tool
// allowlist, the policy, and whether the context is marked unprompted.
//
// The phases, in order: a slash command answers without a turn; admission
// decides whether this message starts a turn or joins the running one;
// prepare gathers what the model is told; execute runs the loop under a
// trace; and the result is recorded and delivered.
func (s *Service) run(ctx context.Context, input ports.Message, options agent.RunOptions, policy Policy) (err error) {
	// A steer that landed after the turn's last step boundary was accepted
	// and never read. It becomes a turn of its own once this one has
	// delivered, rather than being dropped: from the owner's side a steer is
	// a message they sent, and the one thing it may never do is disappear.
	//
	// A defer, so it runs after every path that delivers a reply, and it runs
	// after the deferred release below because defers unwind in reverse. The
	// error paths leave err set and take nothing further on: a turn that
	// failed has already told the owner something went wrong, and following
	// it with an answer to the steer would bury that.
	var steered []ports.Message
	defer func() {
		if err != nil || len(steered) == 0 {
			return
		}
		followUp := policy
		followUp.InputAlreadyRecorded = true
		err = s.run(ctx, mergeSteered(steered), options, followUp)
	}()
	durableText := durableMessageText(input)
	if handled, err := s.runCommand(ctx, input, durableText, policy); handled || err != nil {
		return err
	}
	// Admission owns the decision to join or execute.
	admission, err := s.Registry.Admit(ctx, input, policy.RecordConversation)
	if err != nil {
		return err
	}
	if !admission.Owner {
		// The running turn reads this message at its next step boundary;
		// here it only needs to be on the record.
		if policy.InputAlreadyRecorded {
			return nil
		}
		return s.recordInput(ctx, durableText, policy)
	}
	ownerContext := admission.Context
	defer func() { s.Registry.Release(ownerContext) }()
	turn, err := s.prepare(ctx, input, options, policy)
	if err != nil {
		return err
	}
	if turn.refusal != "" {
		return s.Channel.Deliver(ctx, turn.refusal)
	}
	// Reassigning ctx is deliberate: everything downstream -- the delivery
	// and the records -- must be on the traced context, and a second variable
	// would be a way to forget one of them.
	ctx, outcome := s.execute(ctx, ownerContext, input, durableText, turn, policy)
	steered = outcome.steered
	if handled, err := s.reportFailure(ctx, turn.alias, input, outcome, policy); handled || err != nil {
		return err
	}
	outcome.result.Message.Content = s.scheduledMessage(ctx, outcome.result.Message.Content, input.Content)
	outcome.result.Message.Content = s.withNotes(ctx, outcome.result.Message.Content, outcome.notes)
	images := append(outcome.drawn.Images(), generatedImages(outcome.result.Message.Parts)...)
	imageIDs := s.keepImages(ctx, outcome.trace.ID(), images)
	if policy.RecordConversation {
		if err := s.recordTurn(ctx, input.Content, durableText, outcome.result.Message, imageIDs, policy); err != nil {
			return err
		}
	}
	if err := s.deliverReply(ctx, outcome.result, images, imageIDs, policy); err != nil {
		return err
	}
	// Recorded only once delivered, for the reason a reminder is: the owner's
	// next plain reply is read against this, and must not refer to something
	// that never arrived.
	if policy.RecordReply {
		return s.Conversation.Record(ctx, destination.FromContext(ctx).ConversationID(), recordedReply(outcome.result.Message, imageIDs), policy.Source)
	}
	return nil
}

// scheduledMessage is what a scheduled turn sends: the text it gave
// schedule_deliver. A model that ignored the tool still has its reply sent,
// and a run that produced neither says so, visibly and in the log, rather
// than going out as a bare "Noted" line that reads as if it had worked.
func (s *Service) scheduledMessage(ctx context.Context, reply, instruction string) string {
	delivery := services.ScheduledDeliveryFromContext(ctx)
	if delivery == nil {
		return reply
	}
	if delivery.Delivered {
		s.Logger.Info("scheduled turn delivered", "via", "schedule_deliver", "chars", len(delivery.Text))
		return delivery.Text
	}
	if strings.TrimSpace(reply) != "" {
		s.Logger.Warn("scheduled turn delivered", "via", "final reply", "chars", len(reply))
		return reply
	}
	s.Logger.Error("scheduled turn produced no message", "instruction", shortenNote(instruction))
	return "⚠️ A scheduled task ran but produced no message: " + shortenNote(instruction) + "\nAsk me to run it again if you still want it."
}

// withNotes puts the "Noted" line under a reply, unless the person switched
// it off. It goes on the reply itself, before it is recorded, because a web
// thread is redrawn from the record and a line sent only to the surface would
// vanish on the next refetch. A setting that cannot be read leaves the line
// out rather than failing a turn that has already done its work.
func (s *Service) withNotes(ctx context.Context, reply string, notes *memoryNotes) string {
	line := notes.line()
	if line == "" {
		return reply
	}
	if show, err := s.Runtime.ShowMemoryNotes(ctx); err != nil || !show {
		return reply
	}
	if strings.TrimSpace(reply) == "" {
		return line
	}
	return reply + "\n\n" + line
}

// runCommand answers a slash command without starting a turn, reporting
// whether the input was one.
func (s *Service) runCommand(ctx context.Context, input ports.Message, durableText string, policy Policy) (bool, error) {
	if s.Commands == nil || len(input.Parts) > 0 {
		return false, nil
	}
	output, handled, err := s.Commands.Execute(ctx, input.Content)
	if !handled {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	// A web thread is drawn from the conversation record, and the browser
	// refetches it after every reply, so an unrecorded command and its answer
	// would flash and vanish. Telegram keeps its own history, so only web
	// threads record them.
	if dest := destination.FromContext(ctx); dest.Kind == destination.Web && policy.RecordConversation && !policy.InputAlreadyRecorded {
		for _, message := range []ports.Message{{Role: ports.RoleUser, Content: durableText}, {Role: ports.RoleAssistant, Content: output}} {
			if err := s.Conversation.Record(ctx, dest.ConversationID(), message, policy.Source); err != nil {
				return true, err
			}
		}
	}
	return true, s.Channel.Deliver(ctx, output)
}

// preparedTurn is what an admitted turn runs with.
type preparedTurn struct {
	alias, effort string
	history       []ports.Message
	options       agent.RunOptions
	// refusal, when set, is delivered instead of running the turn.
	refusal string
}

// prepare gathers everything the model is told: the documents, the chosen
// model and effort, the capability manifest, and the conversation so far.
func (s *Service) prepare(ctx context.Context, input ports.Message, options agent.RunOptions, policy Policy) (preparedTurn, error) {
	agentContext, err := s.Context.Load(ctx)
	if err != nil {
		return preparedTurn{}, err
	}
	state, err := s.Store.Load(ctx)
	if err != nil {
		return preparedTurn{}, err
	}
	alias, err := s.Runtime.SelectedModel(ctx)
	if err != nil {
		return preparedTurn{}, err
	}
	if refusal := s.unsupportedInput(ctx, alias, input); refusal != "" {
		return preparedTurn{alias: alias, refusal: refusal}, nil
	}
	// Only a turn the owner is present for may draw: an image is billed apart
	// from text, and a scheduled turn would be paying for one nobody asked for.
	if s.ImageOutput != nil && policy.Kind == ports.TraceKindOwner {
		options.OutputModalities = s.ImageOutput(ctx, alias)
	}
	effort, err := s.Runtime.ReasoningEffort(ctx)
	if err != nil {
		return preparedTurn{}, err
	}
	enabledSkills, err := s.Skills.Enabled(ctx)
	if err != nil {
		return preparedTurn{}, err
	}
	manifest := s.capabilityManifest(state, alias, enabledSkills)
	manifest.Tools = s.Loop.ToolNames(ctx, options)
	history := agent.BuildInstructions(agentContext, manifest, agent.TemporalContext{Now: s.Now().In(s.Location), Timezone: s.Timezone})
	history = append(history, policy.Extra...)
	if policy.Kind == ports.TraceKindOwner && slices.Contains(manifest.Tools, "memory") && agent.UserDocumentEmpty(agentContext.User) {
		history = append(history, agent.FirstConversationMessage())
	}
	if policy.IncludeWatchDocument && strings.TrimSpace(agentContext.Watch) != "" {
		history = append(history, agent.WatchDocumentMessage(agentContext.Watch))
	}
	if policy.IncludeRecentHistory {
		history = append(history, s.recentHistory(ctx)...)
	}
	return preparedTurn{alias: alias, effort: effort, history: history, options: options}, nil
}

// unsupportedInput is the refusal for an attachment the model has said it
// does not take, or "". Some providers drop such a part silently and answer
// as if it had never been sent; refusing before the model call is the only
// point at which the owner can be told the difference.
func (s *Service) unsupportedInput(ctx context.Context, alias string, input ports.Message) string {
	if s.PartSupport == nil {
		return ""
	}
	for _, kind := range partKinds(input.Parts) {
		if supported, known := s.PartSupport(ctx, alias, kind); known && !supported {
			return unsupportedPartsMessage(alias, []ports.Modality{kind})
		}
	}
	return ""
}

// recentHistory is the conversation's recent window. Unavailable, the turn
// runs without it rather than failing.
func (s *Service) recentHistory(ctx context.Context) []ports.Message {
	conversationID := destination.FromContext(ctx).ConversationID()
	recent, err := s.Conversation.RecentMessages(ctx, conversationID)
	if err != nil {
		s.Logger.Error("recent conversation window unavailable", "conversation_id", conversationID, "error", err)
		return nil
	}
	return recent
}

// executed is what running the loop left behind.
type executed struct {
	result  agent.RunResult
	err     error
	trace   *services.TraceTurn
	drawn   *services.GeneratedImages
	steered []ports.Message
	notes   *memoryNotes
}

// execute runs the agent loop under a trace, with the surface showing it is
// working, and returns the traced context everything after it must use.
func (s *Service) execute(ctx, ownerContext context.Context, input ports.Message, durableText string, turn preparedTurn, policy Policy) (context.Context, executed) {
	options := turn.options
	// Any approval this turn raises carries its ID, so the turn can be
	// resumed with the outcomes once they are all decided.
	ctx = services.WithTurnID(ctx, services.NewTurnID())
	finishToolProgress := func() {}
	onToolCall := func(ports.ToolCall) {}
	if policy.RecordConversation && s.Presenter != nil {
		onToolCall, finishToolProgress = s.Presenter.ShowToolCalls(ctx)
	}
	// The trace opens before the loop's context is derived, so every model
	// call and tool call the loop makes carries the trace ID.
	ctx, trace := s.beginTrace(ctx, durableText, turn, policy)
	notes := &memoryNotes{}
	options.OnEvent = turnEvents(onToolCall, trace, notes)
	// Only a direct owner turn is steerable: a scheduled turn is deliberately
	// self-contained, and folding an owner message into one would hand it the
	// ambient instruction that isolation exists to prevent.
	turnContext, cancelTurn := context.WithCancel(ctx)
	stopOwnerCancellation := context.AfterFunc(ownerContext, cancelTurn)
	defer func() {
		stopOwnerCancellation()
		cancelTurn()
	}()
	// What generate_image draws lands here rather than in the calling model's
	// reply, and joins the reply's own pictures afterwards. The owner's photos
	// go with it, so the image model can edit what it was shown.
	turnContext, drawn := services.WithGeneratedImages(turnContext, input.Parts)
	options.PendingInput = func() []ports.Message { return s.Registry.Pending(ownerContext) }
	stopTyping := func() {}
	if s.Presenter != nil {
		stopTyping = s.Presenter.StartTyping(ctx)
	}
	result, runErr := s.Loop.Run(turnContext, turn.alias, turn.effort, input, turn.history, options)
	stopTyping()
	finishToolProgress()
	steered := s.Registry.Release(ownerContext)
	// Completed here, before anything can return early: a turn that hit the
	// step limit or that the owner stopped is the one whose trace is most
	// worth having.
	trace.Complete(ctx, result.Message.Content, runErr, result.Usage)
	return ctx, executed{result: result, err: runErr, trace: trace, drawn: drawn, steered: steered, notes: notes}
}

// beginTrace opens the turn's trace. A failed session lookup costs the trace
// its grouping, not the turn: an ungrouped trace is still the whole record of
// what ran.
func (s *Service) beginTrace(ctx context.Context, durableText string, turn preparedTurn, policy Policy) (context.Context, *services.TraceTurn) {
	dest := destination.FromContext(ctx)
	session, err := s.Conversation.SessionID(ctx, dest.ConversationID())
	if err != nil {
		s.Logger.Error("conversation session unavailable", "conversation_id", dest.ConversationID(), "error", err)
	}
	return s.Traces.Begin(ctx, ports.Trace{
		ConversationID: dest.ConversationID(),
		Session:        session,
		Channel:        string(dest.Kind),
		Source:         policy.Source,
		Kind:           policy.Kind,
		Model:          turn.alias,
		Effort:         turn.effort,
		Input:          durableText,
	})
}

// reportFailure records the turn's usage and, when the loop ended without an
// answer, tells the owner why. It reports whether the turn is over.
func (s *Service) reportFailure(ctx context.Context, alias string, input ports.Message, outcome executed, policy Policy) (bool, error) {
	runErr := outcome.err
	usageErr := s.Runtime.RecordUsage(ctx, alias, outcome.result.Usage)
	var notice string
	switch {
	case errors.Is(runErr, context.Canceled) && ctx.Err() == nil:
		// Stopped by the owner, not by the surface going away: the notice
		// goes out on ctx so it still reaches them.
		notice = "Stopped. Ask whenever you want to continue."
	case errors.Is(runErr, agent.ErrToolStepLimit):
		notice = "I ran out of tool-call steps working on that before I could finish. Try a narrower request, or ask me to continue."
	case errors.Is(runErr, ports.ErrUnsupportedInput) && len(input.Parts) > 0:
		// A provider that never said what the model takes answers by
		// refusing the attachment itself. That is the fact the check before
		// the turn reports, so the owner gets the same sentence rather than
		// the provider's deserialization error.
		notice = unsupportedPartsMessage(alias, partKinds(input.Parts))
	case runErr != nil:
		// Anything else -- a provider outage, a rate limit, a bad key, a
		// timeout -- used to reach only the log, and the person who asked saw
		// the typing indicator stop and nothing more. A turn someone is waiting
		// on says so in a sentence; the cause stays in the log, since the
		// provider's wording means nothing to most of the family. A turn
		// nobody asked for (a schedule, a check-in) stays quiet as before.
		if policy.Kind == ports.TraceKindOwner && ctx.Err() == nil {
			if err := s.Channel.Deliver(ctx, failedReplyNotice); err != nil {
				return true, errors.Join(runErr, err)
			}
		}
		return true, runErr
	}
	if usageErr != nil {
		return true, usageErr
	}
	if notice == "" {
		return false, nil
	}
	return true, s.Channel.Deliver(ctx, notice)
}

// failedReplyNotice is what a person sees when their turn failed for a reason
// they cannot act on beyond trying again.
const failedReplyNotice = "Sorry, I couldn't answer that. The AI service I use didn't respond properly. Please try again in a moment."

func (s *Service) recordInput(ctx context.Context, durableText string, policy Policy) error {
	conversationID := destination.FromContext(ctx).ConversationID()
	return s.Conversation.Record(ctx, conversationID, ports.Message{Role: ports.RoleUser, Content: durableText}, policy.Source)
}

// recordTurn puts the input and the reply on the conversation record, and
// titles a web thread after what its owner asked.
func (s *Service) recordTurn(ctx context.Context, text, durableText string, reply ports.Message, imageIDs []string, policy Policy) error {
	dest := destination.FromContext(ctx)
	if !policy.InputAlreadyRecorded {
		if err := s.recordInput(ctx, durableText, policy); err != nil {
			return err
		}
	}
	if err := s.Conversation.Record(ctx, dest.ConversationID(), recordedReply(reply, imageIDs), policy.Source); err != nil {
		return err
	}
	if dest.Kind == destination.Web && s.Threads != nil {
		if err := s.Threads.SetThreadTitle(ctx, dest.ThreadID, truncateThreadTitle(text)); err != nil {
			s.Logger.Error("thread auto-titling failed", "thread_id", dest.ThreadID, "error", err)
		}
	}
	return nil
}

// deliverReply sends what the owner sees: nothing for a silent heartbeat,
// then the thinking when they asked to see it, the text, and the images.
func (s *Service) deliverReply(ctx context.Context, result agent.RunResult, images []ports.ContentPart, imageIDs []string, policy Policy) error {
	// Checked before the thinking block, not just before the reply: a silent
	// heartbeat that still pushed its reasoning would be the notification the
	// silence protocol exists to prevent.
	if policy.SuppressSilentReply {
		// A structured decision wins over the text reply: a model that
		// called heartbeat_respond has already said what it wants delivered,
		// and its prose is working notes. The sentinel stays as the fallback
		// for a model that answered without calling the tool.
		if response := services.HeartbeatResponseFromContext(ctx); response != nil && response.Responded {
			if !response.Notify {
				return nil
			}
			return s.Channel.Deliver(ctx, response.Text)
		}
		if silentReply(result.Message.Content) {
			return nil
		}
	}
	if err := s.deliverThinking(ctx, result.ReasoningContent); err != nil {
		return err
	}
	// A reply that is only a picture has no text to send ahead of it, and an
	// empty message would be a blank bubble on the web and an API error on
	// Telegram.
	if strings.TrimSpace(result.Message.Content) != "" || len(images) == 0 {
		if err := s.Channel.Deliver(ctx, result.Message.Content); err != nil {
			return err
		}
	}
	return s.deliverImages(ctx, imageIDs, images)
}

// deliverThinking shows the model's reasoning when the owner has asked to
// see it.
func (s *Service) deliverThinking(ctx context.Context, reasoning string) error {
	if strings.TrimSpace(reasoning) == "" {
		return nil
	}
	showThinking, err := s.Runtime.ShowThinking(ctx)
	if err != nil || !showThinking {
		return err
	}
	return s.Channel.Deliver(ctx, ports.ThinkingPrefix+reasoning)
}

// unkeptImage is what the conversation records for an image that was shown
// but not stored, so a later read does not point at something that never was.
const unkeptImage = "[image generated, not kept]"

// generatedImages is the pictures in a model's reply.
func generatedImages(parts []ports.ContentPart) []ports.ContentPart {
	var images []ports.ContentPart
	for _, part := range parts {
		if part.Type == ports.ModalityImage {
			images = append(images, part)
		}
	}
	return images
}

// keepImages stores each image under the turn's trace and returns their
// identifiers, "" for one that was not kept. Tracing off means no trace and
// nothing kept; a failed save is logged and costs the image its later
// reloads, not the turn its reply.
func (s *Service) keepImages(ctx context.Context, traceID string, images []ports.ContentPart) []string {
	ids := make([]string, len(images))
	if s.Images == nil || traceID == "" {
		return ids
	}
	for i, image := range images {
		id, err := s.Images.SaveImage(ctx, traceID, image)
		if err != nil {
			s.Logger.Error("generated image not kept", "trace_id", traceID, "error", err)
			continue
		}
		ids[i] = id
	}
	return ids
}

// recordedReply is the reply as the conversation keeps it: text, with each
// image replaced by a reference to where it was kept.
func recordedReply(reply ports.Message, imageIDs []string) ports.Message {
	reply.Parts = nil
	if len(imageIDs) == 0 {
		return reply
	}
	references := make([]string, 0, len(imageIDs))
	for _, id := range imageIDs {
		if id == "" {
			references = append(references, unkeptImage)
		} else {
			references = append(references, ports.ImageMarker(id))
		}
	}
	reply.Content = strings.TrimSpace(strings.TrimSpace(reply.Content) + "\n\n" + strings.Join(references, "\n"))
	return reply
}

// deliverImages shows each image on the surface the turn runs on. A surface
// that cannot is told in words, once, rather than left with a reply that
// silently lost its picture.
func (s *Service) deliverImages(ctx context.Context, ids []string, images []ports.ContentPart) error {
	if len(images) == 0 {
		return nil
	}
	unsupported := func() error {
		return s.Channel.Deliver(ctx, "I made an image, but this chat can't show images. Open the conversation in the web panel to see it.")
	}
	channel, ok := s.Channel.(ports.ImageChannel)
	if !ok {
		return unsupported()
	}
	for i, image := range images {
		err := channel.DeliverImage(ctx, ids[i], image)
		if errors.Is(err, ports.ErrImagesUnsupported) {
			return unsupported()
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// mergeSteered folds undrained steers into the single input a turn takes.
//
// They are one turn rather than one each because that is what they would have
// been had the turn drained them: steering appends everything pending to the
// same step, and two messages the owner typed seconds apart are almost always
// one thought. Parts carry over so a steered image is not silently reduced to
// its caption.
func mergeSteered(messages []ports.Message) ports.Message {
	if len(messages) == 1 {
		return messages[0]
	}
	merged := ports.Message{Role: ports.RoleUser}
	texts := make([]string, 0, len(messages))
	for _, message := range messages {
		if trimmed := strings.TrimSpace(message.Content); trimmed != "" {
			texts = append(texts, trimmed)
		}
		merged.Parts = append(merged.Parts, message.Parts...)
	}
	merged.Content = strings.Join(texts, "\n")
	return merged
}

// partKinds lists each modality present in parts once, in first-seen
// order, so a message with three photos asks the model-support question once.
func partKinds(parts []ports.ContentPart) []ports.Modality {
	var kinds []ports.Modality
	for _, part := range parts {
		if !slices.Contains(kinds, part.Type) {
			kinds = append(kinds, part.Type)
		}
	}
	return kinds
}

// unsupportedPartsMessage tells the owner the selected model cannot read what
// they attached, naming every kind the message carried.
func unsupportedPartsMessage(alias string, kinds []ports.Modality) string {
	nouns := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		nouns = append(nouns, partNoun(kind))
	}
	return fmt.Sprintf("The current model (%s) does not accept %s. Send the content as text, or switch models with /model.", alias, strings.Join(nouns, " or "))
}

func partNoun(modality ports.Modality) string {
	switch modality {
	case ports.ModalityImage:
		return "images"
	case ports.ModalityFile:
		return "files"
	default:
		return string(modality)
	}
}

// durableMessageText is what the conversation record keeps of a message
// that carried parts: the bytes never persist, so the record names what was
// attached. The surface's placeholder prompts are dropped because they were
// never the owner's words.
func durableMessageText(message ports.Message) string {
	text := strings.TrimSpace(message.Content)
	if len(message.Parts) == 0 {
		return text
	}
	if text == "Describe this image." || text == "Read this file." {
		text = ""
	}
	for _, part := range message.Parts {
		marker := "[image attached]"
		if part.Type == ports.ModalityFile {
			marker = "[file attached: " + part.Filename + "]"
		}
		if text != "" {
			text += "\n"
		}
		text += marker
	}
	return text
}

// turnEvents is the one subscriber to the loop's event stream. It feeds three
// consumers that want the same moments for different reasons: the surface's
// live "Calling X..." indicator, the trace, and the "Noted" line. Keeping them
// on one subscription is what guarantees the record and what the owner saw
// describe the same turn.
func turnEvents(onToolCall func(ports.ToolCall), trace *services.TraceTurn, notes *memoryNotes) func(agent.Event) {
	return func(event agent.Event) {
		notes.observe(event)
		switch event.Kind {
		case agent.EventToolStart:
			onToolCall(event.Call)
			trace.ToolStarted(event.Call)
		case agent.EventToolEnd, agent.EventToolError:
			trace.ToolFinished(event.Call, event.Output, event.Err)
		}
	}
}

// capabilityManifest is the base manifest populated with the active model,
// configured repositories, and available skills for this turn.
func (s *Service) capabilityManifest(state ports.State, activeModel string, skills []ports.SkillSummary) agent.CapabilityManifest {
	manifest := s.Manifest
	manifest.ActiveModel = activeModel
	// Check-ins are per account, so only a person who switched them on is
	// told they happen -- and told to feed the watch list they read.
	if !state.Agent.Heartbeat {
		manifest.Heartbeat = ""
	}
	manifest.Repositories = make([]string, 0, len(state.Repositories))
	for name := range state.Repositories {
		manifest.Repositories = append(manifest.Repositories, name)
	}
	manifest.Skills = make([]agent.SkillDescriptor, 0, len(skills))
	for _, skill := range skills {
		manifest.Skills = append(manifest.Skills, agent.SkillDescriptor{Name: skill.Name, Description: skill.Description})
	}
	return manifest
}

// truncateThreadTitle cheaply derives a web thread's auto-title from its
// first user message: no separate model call for v1.
func truncateThreadTitle(text string) string {
	const maxRunes = 60
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}
