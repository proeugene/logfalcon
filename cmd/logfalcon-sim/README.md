# LogFalcon simulator

The simulator connects the Go collector to an in-memory MSP controller and
serves the real dashboard. Use it to demonstrate a copy, inspect a download
or reproduce a failed transfer without a Pi or USB device.

**Mac** or **Lenovo Codex container** — from the repository root with Go 1.27

```sh
go run ./cmd/logfalcon-sim
```

Open the printed `http://127.0.0.1:<port>/sim` URL on the same machine.
The listener accepts only IPv4 loopback and the printed Host. Use
`--port 8080` for a fixed local port. A browser on another machine needs
a tunnel to the same loopback port in the environment running the command.
The dashboard alone is at `/`.

For the [Blackbox Viewer handover](../../docs/BLACKBOX_VIEWER.md), choose
**Try Blackbox Viewer handover** or start with `--scenario viewer`. Allow
about 20 seconds for the paced copy. Choose **Use Blackbox Viewer**, then
expand the three recordings. Try a single download and tick two for a ZIP.
The flash estimate uses synthetic data. These files exercise the workflow
and do not demonstrate real playback. No appliance diagnostics are exposed.

1. Run **Copy a recording** twice to see the same 64 KiB collected twice.
   Open **Library** in the dashboard to inspect matching copies. Open
   **Recording health** to see two synthetic samples spanning 1,000 µs.
   Favourites and flying session edits remain disabled in preview.
2. Run **Add a second recording** to see the retained prefix and added header.
3. Run **Repeat a recording in one dump** to see a match within that dump.
4. Run **Recording missing its end**. The transfer succeeds because every
   reported byte arrived. The inspector warns about the incomplete recording.
5. Try **Insufficient storage**. Only the simulated collector sees zero free
   space. The dashboard still shows the real temporary filesystem.
6. Try **Disconnect halfway**. Inspect the temporary directory printed at
   startup for a 32 KiB partial file. Run a fresh copy to recover.

Choose an initial scenario with `--scenario`. The available names are
`copy`, `viewer`, `append`, `duplicate`, `truncated`, `low-space`, `retry`, `disconnect`, `wrong-address`, `empty`, `busy`,
`sd-card` and `inav`. The retry scenario sends one wrong offset at 32 KiB.
The wrong-address scenario repeats it until the collector gives up.

**Mac** or **Lenovo Codex container** — for a single unpaced run with no HTTP server

```sh
go run ./cmd/logfalcon-sim --once --scenario retry
go run ./cmd/logfalcon-sim --once --scenario disconnect
```

Final status goes to stdout as JSON and collector logs go to stderr. The
disconnect example deliberately exits nonzero. Each invocation starts fresh.
Ctrl+C waits for an active simulation to finish. Normal exit removes the
private temporary directory, including partial files. A forced kill can leave
that directory behind.

The preview allows individual and selected ZIP downloads. Editing, deletion,
settings, software updates and controller erasure are disabled. Disk space is
measured on the temporary filesystem except for the low-space injection. Each
synthetic recording starts with a header and two I frames. The truncated
scenario omits the end event. The controls show the latest diagnosis and
inspect the actual saved bytes once per successful collection. Failed runs
clear the inspection and leave the comparison reference intact. Matches use
only eligible recording ranges from the previous inspected copy. See the
[inspector](../logfalcon-inspect/README.md) and [diagnostics tool](../logfalcon-diagnose/README.md)
for the evidence limits. Hardware, USB timing and power loss need separate tests.

## Access through SSH

Container loopback and host loopback are separate on lenovo-ai. The portable
Linux build lets the simulator run as an ordinary user on the SSH host without
Go, Docker port publication or a service installation. It uses the same
loopback-only listener. Leave other hosts and devices off the listening address.

**Lenovo Codex container** — build the portable executable and record its digest

```sh
make simulator-linux
sha256sum bin/logfalcon-sim-linux-amd64
```

**Mac** — forward a private browser port and open a shell on the Lenovo

```sh
ssh -o ExitOnForwardFailure=yes -L 127.0.0.1:8765:127.0.0.1:8765 eugene@lenovo-ai
```

For a phone, configure the SSH client to forward local 127.0.0.1 port 8765
to 127.0.0.1 port 8765 on the Lenovo. The SSH connection must remain active
while the browser is in the foreground. Each device needs its own tunnel.

**Lenovo host via SSH** — after copying the verified executable to a private
directory, start one instance from that directory as your normal account

```sh
./logfalcon-sim-linux-amd64 --port 8765 --scenario copy
```

Open [the simulator](http://127.0.0.1:8765/sim) on the forwarding device.
Use the exact address and port above because the server checks Host and
Origin. Ctrl+C stops the simulation. The simulator contains synthetic data
only, and any local user of the SSH host can reach its loopback listener.
