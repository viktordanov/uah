<!-- memoria:section id="overview" files="main.go" -->
# Compaction request probe

<!-- memoria:export id="summary" -->
`go run ./tools/compactprobe` sends compacted request shapes to gpt-6.2-astra on openai-codex and keeps each raw HTTP response: a history unchanged, with its tool outputs stubbed in place, with its calls and outputs deleted, without its reasoning items, and with a call that has no output. It is experiment E1 of the [compaction strategies](../../docs/design/compaction-strategies.md). It makes real model calls.
<!-- /memoria:export -->

The probe uses uah's own openai-codex client and login (`embedded.DefaultProviders`), so it never reads a credential file. The client sends to a proxy on 127.0.0.1, which forwards each request to the ChatGPT backend and writes the exchange to disk. The proxy never writes a request header, and it removes `Set-Cookie` and `X-Codex-Turn-State` from the saved response headers.

## Run it

Run each command from the repository root, in this order:

```sh
go run ./tools/compactprobe -phase build                 # two turns in which the model calls read_station_log three times
go run ./tools/compactprobe -phase extend -effort high   # one more turn, which gives reasoning items after every tool output
go run ./tools/compactprobe -phase probe                 # the variants, each with the same last user message
```

- `build` goes on from a saved history, so a run that stops can be started again.
- `-max` is the most requests the proxy sends upstream, counted over every run in the folder (`requests.count`). Over the limit, the proxy refuses the request and does not send it.
- `-model` and `-effort` set the model and the reasoning effort (default gpt-6.2-astra, medium).
- `-dir` sets the output folder (default `~/.uah/cache/compaction-lab/e1`).

## What it records

Each request `NN-<label>` writes four files to the output folder:

| File | Contents |
| --- | --- |
| `.req.json` | The request body, decompressed from zstd |
| `.resp.headers.json` | The status and the response headers |
| `.resp.body` | The raw event stream |
| `.summary.json` | The event types, the keys of the final response, `input_transformations`, `reasoning` and `truncation` from `response.created` and `response.completed`, the usage with its per-item `attribution`, and each quoted word such as `prefix_mismatch` |

The folder also has `history.json` (the conversation as uah's items) and `probe.txt` (one line for each variant, with its reported tokens).

The files contain model text. Do not commit them.

The backend sends its event stream to the proxy without a `Content-Type`, and the client frames events only for `text/event-stream`. The proxy adds that header. This is a side effect of the capture, not of uah.
<!-- /memoria:section -->
