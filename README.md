# 整理 seiri

Seiri is the first step of Japan's 5S method: sort what you need from what you do not.
Doubtful things get a red tag and move to a holding area before anyone throws them out.
This does that for your computer. macOS first, Linux works too.

![Seiri in a terminal, demo data](docs/home.webp)

    curl -fsSL https://raw.githubusercontent.com/real-kijmoshi/seiri/main/install.sh | bash
    seiri demo    # made-up data, touches nothing
    seiri         # the real thing

It looks around, selects only what is safe, and shows one number. Enter clears it,
`→` looks inside, `space` picks, `/` lets you say what you want, `i` tells you what things are.
Afterwards you see before and after, measured again.

    seiri bench   # compare now with your first run
    seiri undo    # put the last batch back
    seiri purge   # delete what is set aside, for good
    seiri scan --json

## Rules it follows

- Scanning only reads. It starts your shell six times to time it and never runs the tools it finds.
- Cleared files move to `~/.seiri/held`. Deleting is a second, separate yes.
- Files in use, or used by a startup item, stay. If that cannot be checked, they stay too.
- Uninstalling an app takes only folders named exactly after its bundle id. Apple apps are off limits.
- Unknown caches and leftovers of removed apps are never preselected.
- Build folders must be ignored by git and sit next to the file that rebuilds them.
- Keys, credentials, mail, iCloud and top-level folders are blocked in `guard()`, whatever a scanner says.
- Uninstall, move and brew commands are shown in full and each needs its own yes.
- Shell history is only counted, on this computer. The counts show whether you use a tool.

## What the assistant gets

Only when you press `/` or `i`, through your own `claude` or `codex` command.
`/` sends names, folder paths, sizes and descriptions. `i` sends names and package versions.
It has no tools (Codex: a read-only sandbox) and can only point at things seiri already found. You still approve.

## Not there yet

Windows. Apple signing. Login items that only System Settings shows.
Every change is tested on a real Mac and on Linux, including a clean and an undo.

Plain Go, no dependencies: `go test ./... && go build`.
