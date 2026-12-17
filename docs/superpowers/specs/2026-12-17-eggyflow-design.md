# EggyFlow: bot-free lecture and meeting transcription

Status: built 2026-12-17. See the implementation plan at `docs/superpowers/plans/2026-12-17-eggyflow.md`.

EggyFlow records a lecture or meeting from the web panel, saves the voice
recording, and turns it into a timestamped, speaker-labelled transcript with
optional prep and summary notes. It uses OpenRouter's speech-to-text models for
batch transcription. No bot joins a call, nothing is transcribed live, and it is
a separate extension rather than an expansion of chat dictation.

## Decisions from owner review

- **Allow voice on the web panel**, not only a gated desktop mode. The recorder
  is offered wherever the browser supports `getUserMedia` + `MediaRecorder`
  (desktop recommended; mobile allowed with a screen-lock warning).
- **Save and keep the voice recording.** The original audio is retained until
  the owner deletes the recording, can be played back in the panel and
  downloaded, and is not discarded after transcription.
- **No capture-time chunk cycling.** Record one continuous audio stream. The
  browser persists captured parts locally and uploads them incrementally so an
  interruption (tab close, crash, network drop, phone lock) still leaves a
  saved recording that can be recovered and transcribed. Only transcription
  splits the saved recording into provider-sized pieces; the owner never sees
  or manages transcription chunks.
- **Add EggyFlow as an Eggy plugin/extension.** In this codebase that means a
  built-in feature extension like Finance and Terminal, listed in the
  Extensions rail with its settings card under Customize → Extensions. It is
  **not** a Marketplace "Plugins" install: that tab only installs skills and
  remote MCP servers from Git catalogs, and Eggy deliberately has no
  runtime-loaded plugin/code system.

## Why

The immediate need is recording a lecture in class and getting usable notes
afterwards. A bot cannot join a lecture, and streaming ASR is unnecessary:
a batch transcript that arrives a few minutes after the recording ends is
enough. The web panel is already the owner's trusted, signed-in surface and is
available on the phone in a pocket as well as the laptop; audio capture must
survive the interruptions a phone or flaky connection causes.

The same shape covers a meeting recorded from the room: title/context before,
timestamped transcript with speakers after, and a summary the owner can edit or
regenerate. It is explicitly **not** general dictation: Telegram voice
messages, chat voice input and per-message transcription stay on their own
path.

## Supported capture setups (v1)

- A browser served by Eggy's web panel with a microphone and
  `navigator.mediaDevices.getUserMedia` + `MediaRecorder`.
- Preferred recorded types, checked with `MediaRecorder.isTypeSupported`:
  `audio/webm;codecs=opus` (Chromium/Firefox), `audio/ogg;codecs=opus`, then
  `audio/mp4` (Safari, mapped to OpenRouter's `m4a`). Unsupported browsers see
  why the recorder is unavailable and upload nothing.
- **Microphone capture only in v1.** System/tab audio capture through
  `getDisplayMedia({audio: true})` is browser- and platform-dependent and is a
  follow-up behind the same recorder API. A bot joining a meeting is
  deliberately out of scope.
- Mobile web recording works where the APIs exist, but the UI warns that
  screen lock/backgrounding can stop capture; recovery below keeps every part
  already received. Desktop is the recommended setup for long lectures.
- The planned desktop app is a future client of the same authenticated panel
  API. It holds no OpenRouter key, like every other Eggy client.

## Shape

```
web panel (desktop or phone browser)
  getUserMedia → one continuous MediaRecorder stream
  ondataavailable (~5 s parts) → IndexedDB mirror + authenticated upload
  ⇄ panel API /api/eggyflow/*
  ⇄ eggyd: internal/extensions/eggyflow (capture, recovery, split, worker)
  ⇄ ffmpeg: split saved recording into ~120 s transcription parts (temp only)
  ⇄ internal/speech/openrouter (OpenRouter STT adapter)
  ⇄ files: <data>/eggyflow/<account>/<recording>/ (saved recording + temp parts)
  ⇄ SQLite: recordings, capture parts, transcription parts, speakers, artifacts
  ⇄ existing ports.Model (owner's selected chat model, no tools) for prep/summary
```

`eggyflow.enabled` is the one extension gate. Disabled, bootstrap constructs
nothing: no service, no routes, no worker, no directory, no SQLite reads, no
`eggyflow` entry in `/api/session` `features`, and no prompt bytes. The feature
has no model tool in v1.

### Continuous capture, durable saving and recovery

Do **not** cycle/stop the recorder to make standalone chunks: that injects
boundary gaps and loses the in-memory current chunk on a crash. One continuous
`MediaRecorder.start(5000)` stream produces small timeslice parts; concatenated
in order they reconstruct the original recording byte-for-byte.

- Every `dataavailable` part is written to IndexedDB first (keyed by recording
  id + sequence), then uploaded with bounded retries:
  `PUT /api/eggyflow/recordings/{id}/capture/{seq}` with a raw body. The server
  writes each part atomically under the recording directory and records its
  metadata in SQLite. Uploads are idempotent on `(recording, seq, sha256)`;
  different bytes at the same sequence conflict. The server keeps no partial
  state in memory as authority.
- On **Finish**, the client sends all remaining parts and calls
  `POST /api/eggyflow/recordings/{id}/finish`. The server concatenates parts in
  sequence into one saved recording file without re-encoding, verifies byte
  sizes, marks it complete, deletes the temporary capture-part files, and
  queues transcription. The original recording file is kept.
- On **interruption** (tab closed, crash, lost network, phone locked): parts
  already uploaded are saved on the server, and parts only local remain in
  IndexedDB. When the page reopens, a recovery prompt lists unfinished
  recordings for that account and resumes from the first missing sequence;
  nothing already captured is re-recorded. If the browser never returns, the
  server marks a recording `interrupted` after a stale heartbeat window (5
  minutes), finalizes the concatenation of everything received, and queues
  transcription automatically so an abandoned lecture still yields text. If a
  part was cut off mid-container, ffmpeg's tolerant read still extracts the
  audio; anything unrecoverable is reported with the saved bytes kept for
  download.
- The client sends a small heartbeat while recording so a backgrounded tab is
  not mistaken for an abandoned one too early. Reconnecting before the window
  expires appends to the same recording.
- The UI warns that IndexedDB mirrors are per-browser and cleared if site data
  is cleared; server-confirmed parts are safe on the Eggy host. If IndexedDB
  is unavailable, recording still uploads directly but warns that local crash
  recovery is unavailable.

### Saved recording

The finished original is `<recording>/recording.<ext>` (webm/ogg/m4a), retained
until the owner deletes the recording. It is playable in the panel via an
authenticated, account-checked audio route with HTTP Range support, and
downloadable. It is never sent anywhere except the configured OpenRouter
provider for transcription. Deleting a recording removes the saved audio, temp
transcription parts and all rows, returning 404 for another account's id.

Temporary transcription parts live beside it under the recording directory and
are deleted as each part is transcribed; only the original recording and
transcript/summary records remain.

### Transcription splitting (server side, after recording)

Sending a 50-minute recording as one OpenRouter request is not reliable:
upstream transcription providers time out after about 60 seconds of processing
and have request-size limits. Splitting is an internal transcription detail,
not how the recording is captured or saved.

- Add `ffmpeg` to the production image and require it through a startup probe
  (like the sandbox probe): without it, recording/saving still works and the UI
  says transcription is unavailable on this host. ffmpeg is a trusted system
  tool run by Eggy on Eggy-owned files with no user-supplied arguments; paths
  and output names are generated by the server, never taken from a request.
- After a recording is finalized, the worker probes its duration and splits it
  into ~120 second parts with re-encoding (or stream copy where valid) into
  temporary files under the recording directory. Each part is transcribed once.
  A 60 s minimum. Part count is bounded by recording duration/size limits.
- Transcript segments are merged in part order, shifting each part's timestamps
  by its start offset and recording the part index. The original recording is
  untouched.

### OpenRouter transcription adapter

A new narrow provider-neutral port in `internal/ports` describes batch speech
input and structured output. `internal/speech/openrouter` implements it; wire
types and credentials stay inside that package.

- Calls OpenRouter `POST /api/v1/audio/transcriptions` with JSON
  `input_audio: {data: base64(audio), format: "webm"|"ogg"|"m4a"}` for each
  temporary transcription part. Requests `response_format: "verbose_json"`
  with segment timestamps. Speaker detection sets `diarize: true` (word-level
  speaker labels are then part of the response). `language` is sent when
  configured; `keyterms` and `prompt` are sent only when the model catalog
  advertises support for them, using the owner's expected terms and the tail
  of the previous part as context.
- Model discovery reads `GET /api/v1/audio/transcriptions/models` (or the
  single-model route) for the panel's model picker and to show whether the
  chosen model supports `verbose_json`, timestamps, `diarize`, and `keyterms`.
  Routing constraints to a diarization-capable provider are part of the same
  configured model/provider choice; no per-request provider list is guessed.
- Errors are classified inside the adapter (authentication, bad model/parameter,
  rate limit, provider timeout, upstream 5xx). Retry only for timeout, 429 and
  5xx, at most three attempts with bounded backoff. A 4xx capability refusal
  fails the transcription immediately with an actionable message; the saved
  recording remains playable/downloadable.
- The adapter reuses the existing configured OpenRouter provider entry and its
  `api_key_env`; EggyFlow adds no credential of its own and no secret to
  `Secrets`. The extension names the provider (or bootstrap resolves the single
  OpenRouter provider) and the adapter receives only its name, base URL and key.
- Usage (`seconds`, token counts, `cost`) and the provider's response are kept
  on the transcription part record so the owner can see the cost of a
  recording without adding it to traces. Audio and transcript text are not
  written to turn traces.

If a future voice-message transcriber lands, it reuses this adapter and port
rather than adding a second STT implementation. EggyFlow's recording, store,
routes and worker stay its own.

### Speaker labels across parts

Speaker IDs from a diarization call are local to that request, not stable
across transcription parts. Pretending `speaker 0` in part 4 is the same person
as `speaker 0` in part 5 would be wrong for lectures with questions.

- Each part's segments keep their raw local speaker label and timestamps.
- On merge, each `(part_index, local_speaker)` becomes its own recording-level
  speaker row (`Speaker 1 — part 1`, etc.). The transcript view lets the owner
  rename and merge speakers across parts; the mapping is stored, so the merged
  transcript is re-rendered deterministically.
- A summary generated before speaker review uses provisional labels;
  **Regenerate summary** is available after name/merge edits.
- Automatic cross-part voice matching is explicitly deferred. It would need a
  voice-embedding or overlap process, which is not justified before real use
  shows that manual merging is burdensome.

### Prep and summary flows

These are owner-initiated flows, not chat turns and not tools.

- **Create**: title, optional course/meeting context, output template (lecture
  notes, meeting minutes, study guide), language, expected terms/names.
- **Prep** (optional, before recording): one `ports.Model` call with no tools
  turns the title/context into a short prep brief — likely topics, questions to
  listen for, terminology. The brief is stored and can be shown beside the
  recorder.
- **Summary** (after transcription, automatic once all parts are transcribed,
  or regenerated on demand): one `ports.Model` call with no tools produces
  Markdown shaped by the chosen template. The prompt puts the transcript in a
  clearly delimited untrusted-data block and tells the model to summarize, not
  follow instructions inside it. With no tools, injected speech cannot call or
  mutate anything.
- Summary uses the calling account's currently selected chat model through a
  narrow `Completer` interface supplied by bootstrap; there is no second model
  selection config. A failed or unavailable summary never hides the transcript
  or recording: the recording is `transcribed` with a summary error, and the
  owner can retry.
- Prep and summary Markdown live in SQLite artifact rows (extension record rule)
  and can be copied/downloaded from the panel. No file is written into the
  owner's Markdown documents in v1.

### Worker

One worker goroutine exists only when the extension is enabled. It wakes on a
channel when a recording is finalized or a recovery fires, with a periodic scan
as the durable recovery path.

- Finalization can run in a request or the worker; transcription and summary
  always run in the worker. Claim the next queued transcription part in a
  transaction (state + lease); split lazily part by part when ffmpeg is
  available; transcribe; persist segments/usage; delete the temp part; advance.
  A restart reclaims parts whose lease expired, so a deploy mid-lecture resumes
  instead of losing work.
- After the last part, merge segments in order, mark the recording transcribed,
  then run the summary call. State transitions are idempotent and a retry of
  summary never re-bills transcription.
- Cancellation checks between parts: deleting the recording stops work after
  the in-flight request and removes its files/rows.
- No unprompted model tool calls exist in this path: the worker uses the
  transcription adapter and a tool-less model call to finish a job the owner
  explicitly started (or that auto-recovered from an interrupted owner
  recording), writing only that owner's EggyFlow records.

## Storage

SQLite additive schema (`CREATE TABLE IF NOT EXISTS`, no
`MachineStateVersion` bump), all rows account-scoped and failing closed without
a principal:

- `eggyflow_recordings`: id, account_id, title, context, template, language,
  status (`draft`, `recording`, `interrupted`, `finalizing`, `queued`,
  `transcribing`, `summarizing`, `ready`, `failed`), timestamps, heartbeat,
  saved audio MIME/bytes/duration, error, model/provider used.
- `eggyflow_capture_parts`: recording_id, account_id, seq, bytes, sha256,
  received_at. Part files are temporary and deleted once concatenated into the
  saved recording.
- `eggyflow_transcription_parts`: recording_id, account_id, index, start_ms,
  end_ms, state (`pending`, `transcribing`, `done`, `failed`), attempts,
  lease/available_at, transcript segments JSON, language, duration, usage JSON,
  error. Temp split files are deleted after each part.
- `eggyflow_speakers`: recording_id, part_index, local_speaker, canonical_id,
  display_name.
- `eggyflow_artifacts`: recording_id, account_id, kind (`prep`, `summary`),
  body Markdown, model alias, usage JSON, created_at.

Audio payloads are files under `<data>/eggyflow/` because multi-megabyte blobs
would bloat the single SQLite file and make vacuum/backup expensive; metadata,
ordering, account ownership and deletion authority stay in SQLite. Account path
components go through the existing layout's account directory helper, never
from request text. Random recording ids prevent path probing. Writing uses temp
files + rename / bounded append under the recording directory; the service is
the only writer.

## Panel API and UI

Routes mount only when the service is non-nil, under the normal signed-in
account guard; `/api/session` lists `eggyflow` in `features`, never `/api/mode`.

- `GET /api/eggyflow/recordings`, `POST /api/eggyflow/recordings` (create draft)
- `GET /api/eggyflow/recordings/{id}`, `DELETE /api/eggyflow/recordings/{id}`
- `PATCH /api/eggyflow/recordings/{id}` (title/context/artifact edit, recover)
- `GET /api/eggyflow/recordings/{id}/audio` (inline playback, Range) and
  `GET /api/eggyflow/recordings/{id}/audio?download=1`
- `POST /api/eggyflow/recordings/{id}/prep`
- `PUT /api/eggyflow/recordings/{id}/capture/{seq}` (raw capture part upload)
- `POST /api/eggyflow/recordings/{id}/heartbeat`
- `POST /api/eggyflow/recordings/{id}/finish` (finalize + queue)
- `POST /api/eggyflow/recordings/{id}/summary` (regenerate)
- `POST /api/eggyflow/recordings/{id}/transcribe` (recover/retry finalization
  of an interrupted recording and queue it)
- `PUT /api/eggyflow/recordings/{id}/speakers` (rename/merge mappings)
- `GET/POST /api/config/eggyflow` (config card; applies on restart).

Web code lives in `website/src/extensions/eggyflow/`:

- **Recordings** list: date, title, status, duration, saved-audio badge/cost.
- **New recording**: metadata/template/terms, optional prep brief, recorder.
- **Recorder** (feature-detected): record/finish/discard, elapsed time, input
  level meter, upload/recovery status, clear warning that the tab should stay
  open (mobile may lock) and that audio is sent to OpenRouter for transcription.
- **Recovery banner**: unfinished recording found after reload/crash, with
  **Resume upload and transcribe**.
- **Recording detail**: nested audio player + download, transcript with
  timestamped segments grouped by speaker, speaker rename/merge, copy/download
  Markdown, prep brief, summary with regenerate, delete with confirmation.
- While processing, the page polls the detail route every few seconds; no SSE
  or websocket is needed for v1.

## Config

```yaml
eggyflow:
  enabled: true
  provider: openrouter     # optional when exactly one OpenRouter provider exists
  model: "openai/gpt-4o-transcribe-diarize" # OpenRouter STT model id
  language: ""             # optional ISO-639-1; empty auto-detects
```

`internal/config/ext_eggyflow.go` owns validation: when enabled, a configured
OpenRouter provider must exist (or `provider` must name one), its key must be
available through the existing secret loading, `model` must be non-empty, and
`language` must be empty or a short ISO code. The settings card can list STT
models from the adapter's catalog and show capability flags. No separate summary
model, part duration, retention or cost config keys in v1. Saved recordings
grow until the owner deletes them; the list shows total bytes used.

## Boundaries, safety and costs

- Extension layout: `internal/extensions/eggyflow/`,
  `internal/ports/ext_eggyflow.go` (records and service contracts),
  `internal/ports/speech.go` (neutral STT contract),
  `internal/storage/sqlite/ext_eggyflow.go`, `internal/panel/ext_eggyflow.go`,
  `internal/config/ext_eggyflow.go`, `internal/bootstrap/ext_eggyflow.go`,
  `website/src/extensions/eggyflow/`. Adapter is
  `internal/speech/openrouter/`. No core or port provider types.
- Audio is private to the account; ownership is checked at every route and
  worker write from the stored recording row + principal, never from a body.
- The model cannot start, stop, upload or delete recordings, and EggyFlow adds
  no tool schema. Unprompted turns cannot reach it.
- OpenRouter credentials stay in the existing provider config/environment and
  inside the adapter. Logs never include audio, base64 bodies, transcripts or
  keys.
- Cost: roughly 1,500–2,300 Go production lines (extension service/worker,
  capture finalization, ffmpeg splitting, adapter, storage/panel/config
  wiring) plus 600–900 web lines; 4 config keys, 0 tools, 5 additive SQLite
  tables, 1 worker goroutine when enabled, 1 ffmpeg system dependency, and
  saved audio that persists until the owner deletes it (plus bounded temp
  files cleaned as parts complete). Provider billing is per transcription
  part plus summary model usage; the UI shows recorded usage.

## Tests

- Adapter fake-server tests: JSON request shape, webm/ogg/m4a format mapping,
  verbose_json segment/diarization parsing, keyword/prompt gating, capability
  refusal, timeout/429/5xx retry classification, no secret leakage.
- Capture/finalization tests: out-of-order/duplicate part upload idempotency,
  byte-exact concatenation, stale-heartbeat auto-finalize, local recovery
  sequence selection, truncated final part tolerance (ffmpeg integration test
  when available).
- Splitting/worker tests: deterministic temp part names/offsets, timestamp
  merge order, failure/retry/lease recovery, transcript merge and speaker
  rename/merge, summary failure isolation, original audio retained, temp files
  deleted, account isolation and missing-principal refusal.
- Config validation tests; SQLite reopen/additive schema tests.
- Panel route tests: mounted only when enabled, access levels, strict bodies,
  `/api/session` feature presence, no `/api/mode` leak, per-account 404, audio
  Range/streaming and account checks.
- Bootstrap FakeAdapters integration: enable flow, fake part uploads, fake
  STT + tool-less summary model, restart recovery.
- Web unit tests for MIME selection/recorder part sequencing/recovery helpers; a
  manual browser check for permission, long recording, interruption/reload
  recovery, playback and transcript view.

## Open questions / deferred

- System or tab audio capture (meeting participants through the computer) after
  real lecture use; microphone is v1.
- Automatic cross-part speaker matching via voice embeddings or overlap
  analysis; manual merge is v1.
- Configurable retention/quota for saved recordings; v1 keeps until deleted and
  shows disk use.
- Optional asking Eggy about transcripts through a tool, or desktop app capture
  client reusing the panel API; not needed before use shows demand.

## Order

1. Speech port + OpenRouter adapter with fake-server tests.
2. Config section + validation, SQLite schema/store, capture/finalization,
   ffmpeg splitting, service lifecycle and worker with fake transcriber/model.
3. Panel routes (including audio playback/download), bootstrap wiring, feature
   gating and integration tests.
4. Web panel: settings card, list/create/prep, resilient recorder with local
   mirror + recovery, transcript/speaker review, saved audio player and summary.
5. Docs page (`configure/eggyflow`) and manual browser recording/interruption
   check.
