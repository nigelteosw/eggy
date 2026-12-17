---
title: EggyFlow
description: Record a lecture or meeting in the web panel, keep the voice recording, and transcribe it in batches with OpenRouter speech-to-text.
eyebrow: Configure
---

EggyFlow is a built-in extension for recording a lecture or meeting from the
browser without a bot joining a call. It saves the original voice recording,
turns it into a timestamped, speaker-labelled transcript through OpenRouter's
speech-to-text models, and can generate a prep brief before recording and
Markdown summary notes after transcription. It is separate from general chat or
Telegram dictation.

EggyFlow is listed under **Extensions** in the web panel's sidebar only while
it is running. It is an extension, not a Marketplace plugin: Marketplace
"Plugins" only installs skills and remote MCP servers.

## Turn it on

1. Configure an OpenRouter provider under **Settings → Models** (or
   `providers` in `config.yaml`). The provider's key comes from its
   `api_key_env`, for example `OPENROUTER_API_KEY`.
2. In **Customize → Extensions → EggyFlow**, switch on **Enable EggyFlow**,
   choose the OpenRouter provider if there is more than one, and enter a
   speech-to-text model id such as `openai/gpt-4o-transcribe-diarize`.
3. Save and restart Eggy. Like every extension, the enable switch applies on
   the next restart.

Or in `config.yaml`:

```yaml
eggyflow:
  enabled: true
  provider: openrouter      # optional when exactly one OpenRouter provider exists
  model: "openai/gpt-4o-transcribe-diarize"
  language: ""              # optional ISO-639 code; empty lets the model detect it
```

The same voice model can be selected in **Settings → Models** next to the
default text model and image model. Both places write the same
`eggyflow.model` value. The model must be an OpenRouter transcription model;
**Settings → Models** lists available transcription models with a speakers
marker when the catalog reports diarization support.

When EggyFlow is disabled there is no worker, no routes, no panel feature and
no cost.

### ffmpeg

Transcription needs `ffmpeg` on the Eggy server to decode the saved recording
into provider-sized temporary parts. The Docker image includes it. Without
`ffmpeg`, recording, saving, playback and download still work; transcription
reports that it is unavailable, and the saved audio stays safe.

## Recording from the web panel

Open **Extensions → EggyFlow**, create a recording with a title and optional
context, note style and language, then open it and press **Start recording**.

- **Continuous capture.** The browser records one continuous stream with
  `MediaRecorder`. Every few seconds it saves a small capture part in
  IndexedDB and uploads it to Eggy. You never manage chunks.
- **Saved original.** Press **Stop & transcribe**. Eggy concatenates the parts
  into one recording file and keeps it. You can play it back or download it
  from the recording page; it stays until you delete the recording.
- **Interruptions.** If the tab closes, the network drops, or a phone locks,
  parts already uploaded are on the server and parts only in the browser are
  in IndexedDB. Reopen the recording and press **Recover & transcribe** to
  upload anything missing and finish it. If the browser never returns, Eggy
  finalizes everything it received after five minutes without a heartbeat and
  queues transcription automatically.
- **Microphone only.** System/tab audio capture is not part of this version.
  Desktop browsers are recommended for long lectures; supported mobile
  browsers can record but should keep the screen awake.

Transcription uses the model you chose in batches. Eggy internally splits the
saved recording into short temporary parts because OpenRouter's upstream
speech providers time out on long single requests; the parts are deleted as
they are transcribed and are never shown as your recording.

## Speakers, prep and summary

- Speaker labels come from the speech model's diarization and are local to
  each transcription part. In the transcript page, rename speakers; giving two
  speakers the same name merges them in the transcript. Automatic matching of
  a voice across parts is not done.
- **Prep brief** is an optional tool-less call to your selected chat model
  before recording. It suggests topics and questions to listen for from the
  title and context.
- **Summary notes** are generated automatically after transcription with your
  selected text model, shaped by the note style (lecture notes, meeting
  minutes or study guide). You can regenerate them, for example after
  renaming speakers. A failed summary never hides the transcript or audio.
- The transcript is untrusted data in the summary prompt and the model has no
  tools, so speech content cannot call or change anything.

## Privacy and storage

Recordings, transcripts, speaker names and notes are private to the account
that made them. Audio is stored under `<data_dir>/eggyflow/<account>/` as
files; metadata and transcripts are rows in `eggy.db`. The selected audio is
sent to OpenRouter (and whichever upstream speech provider OpenRouter routes
to) for transcription. Nothing is sent to a channel or another account.
Deleting a recording removes its saved audio, transcript, artifacts and rows.

## Limits

- Capture uploads are capped at 16 MiB per part; the browser sends roughly
  five-second parts, far below that.
- Transcription part size is about two minutes of 16 kHz mono WAV; the server
  splits the saved recording now, not the browser.
- Provider transcription errors are retried for timeouts, rate limits and
  server errors; a capability refusal (for example a model that cannot
  diarize) marks the recording failed with the provider's message and keeps
  the audio so you can choose another model and retry.
