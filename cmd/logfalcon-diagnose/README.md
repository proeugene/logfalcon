# Offline diagnosis

Use an existing `LOGFALCON-DIAGNOSTICS/latest.json` from the boot partition,
a saved dashboard `/status` response, a shared transfer status file or the
simulator’s one-shot JSON. The command reads one file or standard input. It
does not contact the appliance, open serial ports, change settings or repair
files.

**Mac** or **Lenovo Codex container** — from the checkout with Go 1.27

```sh
go run ./cmd/logfalcon-diagnose ./latest.json
go run ./cmd/logfalcon-diagnose --json ./status.json
go run ./cmd/logfalcon-sim --once --scenario retry | go run ./cmd/logfalcon-diagnose -
```

The report gives a likely issue, supporting observations, a next action and
limits. JSON adds stable fields `source`, `code`, `severity`, `summary`, `evidence`,
`action` and `uncertainty`. A report exits successfully even when its severity
is `error`. Invalid input, usage and I/O errors exit nonzero.

The analyzer follows structured collector events in journal order on the
exported boot. A later start without a final outcome leaves completion
unconfirmed. Earlier boots cannot supply a current success. Kernel voltage
and filesystem warnings provide context but cannot identify the cause of a
particular transfer. A saved copy and a failed operation can coexist.

Reports use predefined wording and omit source lines, paths, identifiers,
credentials and free-form errors. Keep the original export private. Input
limits are 2 MiB per export, 256 KiB per analyzed journal section and 64 KiB
per status document. Older exports may lack recognizable checkpoints.
Neither historical input nor a recorded success proves the current device
state or confirms usable flight data.
