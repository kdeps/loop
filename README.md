# loop

loop is a coding agent for the terminal and for a window. You start it in a folder, say what you want done, and it reads, changes and runs the files of that folder.

The agent is a [kdeps](https://github.com/kdeps/kdeps) workflow: one `chat` with `loop:` over the file and shell tools. loop writes that workflow for your folder and runs kdeps on it in the background. The model can be a local one, so loop works offline and needs no API key.

```text
$ cd my-project
$ loop
loop> why does the login test fail?
  [search_local, 41ms]
  [read_file, 3ms]
  [bash_exec, 2.1s]
The test expects a 401, and the handler returns a 403 since ...
loop> fix it
```

## Install

You need no Go and no administrator rights. The script downloads the program for your computer, checks it, and installs [kdeps](https://github.com/kdeps/kdeps) too when it is missing, because loop runs its agent with kdeps.

**macOS and Linux**

```bash
curl -LsSf https://raw.githubusercontent.com/kdeps/loop/main/install.sh | sh
```

It installs into `~/.local/bin`. `LOOP_BIN_DIR` names another folder, `LOOP_VERSION=v0.1.0` another release, and `LOOP_NO_KDEPS=1` leaves kdeps alone.

**Windows**, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/kdeps/loop/main/install.ps1 | iex
```

It installs `loop.exe` (the command line) and `loop-window.exe` (the window) into `%LocalAppData%\Programs\loop`, adds that folder to your PATH, and adds loop to the Start menu.

**By hand:** take the file for your computer from the [releases](https://github.com/kdeps/loop/releases), unpack it, and put `loop` in a folder of your PATH.

**With Go:** `go install github.com/kdeps/loop@latest`

Run the script again to update. `loop doctor` checks that loop finds kdeps.

## Use it

| Command | What it does |
|---|---|
| `loop` | Chat with the agent in this terminal |
| `loop "add a test for the parser"` | Run one request, print the answer and leave |
| `echo "summarize this folder" \| loop` | The same from a pipe. Each line is one request |
| `loop window` | Open the agent in a window |
| `loop doctor` | Check that loop can run |

In the terminal chat, `/new` starts a new conversation, `/help` lists the commands, Ctrl+C stops an answer and `/quit` leaves.

loop keeps one conversation for each folder. The next `loop` in the same folder continues it, in the terminal and in the window. `loop --new` starts another one.

### The window

`loop window` opens a page that loop serves on your computer, in a window of its own when Edge, Chrome or Chromium is installed, and in your browser when not. It shows the answer while the model writes it and one line for each tool call. Click the folder name to work on another folder. loop leaves when you close the window.

The page answers only on `127.0.0.1`, and only to the window that loop opened: each run has a secret that the page sends with every request.

## Choose the model

By default loop asks kdeps to choose (`auto`): the best model of your kdeps settings, or the best one that is installed. To get a local model that can call tools, run `kdeps model ministral3` one time.

```bash
loop --model ministral3
loop --model MODEL --backend anthropic   # a cloud model, by the name of the provider
```

Keys of cloud providers go in the settings of kdeps (`kdeps config`), not in loop.

## What the agent may do

| `--mode` | The agent can |
|---|---|
| `read-only` | Read and search files |
| `ask` | Do everything, and ask you before each call that changes something (terminal only) |
| `workspace-write` (default) | Read and write files in the folder, and run commands |
| `full` | Call every tool of kdeps without asking |

The file tools stay inside the folder. A command that the agent runs is not in a sandbox: it has the rights of your user. Use `read-only` or `ask` on files that you cannot lose, or run loop in a container.

## Settings

Flags win over `LOOP_*` variables, and those win over the settings file. `loop help` prints the path of the file: `~/.config/loop/config.yaml` on Linux, `~/Library/Application Support/loop/config.yaml` on macOS, `%AppData%\loop\config.yaml` on Windows.

```yaml
model: auto              # or LOOP_MODEL, --model
backend: ""              # or LOOP_BACKEND, --backend. Empty uses the backend of kdeps
mode: workspace-write    # or LOOP_MODE, --mode
maxRounds: 40            # model calls for one request. Or LOOP_MAX_ROUNDS, --max-rounds
memory: true             # keep facts about a folder for later conversations
tools: [read_file, edit_file, write_file, list_files, search_local, bash_exec]
instructions: |          # goes to the model with each request
  Use tabs in Go files.
kdeps: ""                # path of the kdeps program. Or LOOP_KDEPS, --kdeps
```

`LOOP_HOME` moves the settings and the state of loop to another folder.

## How it works

```text
loop  ->  writes workflow.yaml + resources/agent.yaml for the folder
      ->  starts kdeps run on it, with the folder as the workspace

terminal:  kdeps owns the terminal (prompt, streaming, tool lines, Ctrl+C)
window:    kdeps serves an API on 127.0.0.1, loop serves the page and passes requests on
```

loop writes the workflow under its settings folder, in `workspaces/<folder>-<hash>/`, on each start. kdeps stores the conversation, the memory notes and the models. To see or change the agent itself, read `internal/agent/templates/`: it is plain kdeps YAML.

## Build

```bash
make build     # ./loop
make test
make windows   # dist/loop.exe and dist/loop-window.exe
```

A tag `v*` builds the release for Linux, macOS and Windows.

## License

Apache 2.0. See [LICENSE](LICENSE).
