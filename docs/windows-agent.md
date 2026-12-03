# The agent on Windows

`hstun.exe client -config client.toml` runs the same agent as on Linux ([agent.md](agent.md)). Build it with
`GOOS=windows GOARCH=amd64 go build ./cmd/hstun` (or take `hstun.exe` from a release). Nothing here needs a third-party tool.

## Files

| what | where |
|---|---|
| program | `C:\Program Files\hstun\hstun.exe` |
| config | `C:\ProgramData\hstun\client.toml` (the subscription URL is a secret: give the folder to Administrators and SYSTEM only) |
| state | `%ProgramData%\hstun` (the default `state_dir`): `paths.json`, `subscription.cache` |

```toml
[client]
role         = "entry"
subscription = "https://panel.example/sub/TOKEN"
admin_listen = "127.0.0.1:9110"

[[forward]]
name   = "x1"
listen = "127.0.0.1:20151"
```

Check it first, from an elevated PowerShell:

```powershell
icacls "C:\ProgramData\hstun" /inheritance:r /grant:r "Administrators:(OI)(CI)F" "SYSTEM:(OI)(CI)F"
& "C:\Program Files\hstun\hstun.exe" check -config C:\ProgramData\hstun\client.toml
```

## As a service (`sc.exe create`)

`hstun.exe` speaks the Windows service protocol when the service control manager starts it (`golang.org/x/sys/windows/svc`, already part of
the build), so the built-in `sc.exe` is all you need. In an elevated `cmd.exe` or PowerShell (`sc.exe`, not the `sc` alias of PowerShell):

```powershell
sc.exe create hstun binPath= "\"C:\Program Files\hstun\hstun.exe\" client -config C:\ProgramData\hstun\client.toml" start= delayed-auto DisplayName= "hstun agent"
sc.exe description hstun "hstun entry agent (reads its subscription, picks the best path)"
sc.exe failure hstun reset= 86400 actions= restart/5000/restart/5000/restart/30000
sc.exe start hstun
sc.exe query hstun
```

(The space after each `=` is required by `sc.exe`.) The service runs as `LocalSystem`; to use a lower account add `obj= "NT SERVICE\hstun"`
and give it the folder (`icacls` as above). Stop and remove:

```powershell
sc.exe stop hstun      # the service control manager's stop is a graceful stop: streams in flight get drain_timeout
sc.exe delete hstun
```

Run from a console (not as a service) it behaves like on Linux: Ctrl+C is the graceful stop. Logs go to stderr, which a service does not
have: look at the agent with `hstun sub ... show` (below), or start it from a scheduled task with `cmd /c ... 2>> C:\ProgramData\hstun\agent.log`
if you need a log file.

Look at it (the same commands as on Linux, without `hstun-ctl`):

```powershell
& "C:\Program Files\hstun\hstun.exe" sub -config C:\ProgramData\hstun\client.toml show
& "C:\Program Files\hstun\hstun.exe" sub -config C:\ProgramData\hstun\client.toml paths
```

## Notes

- The network id for the edge check is the default route's adapter name and IPv4 gateway (`GetAdaptersAddresses`), hashed; it is never sent.
- `os` in the diagnostics report is `windows <major>.<minor>.<build>`.
- Not tested on a real Windows host in this change: it compiles (`GOOS=windows go build ./cmd/hstun`), including the service handler and the network id, and the Linux tests cover the logic.
