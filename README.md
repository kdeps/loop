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
| `loop workspaces` | List the folders that loop has worked on, and where it keeps their files |
| `loop doctor` | Check that loop can run |

### The chat

```text
loop> why does the login test fail? see @auth/login_test.go
  @auth/login_test.go: 84 lines
  ✓ read_file  3 ms
  ✓ bash_exec  2.1 s

The test expects a 401, and the handler returns a 403 since ...
```

| At the prompt | What it does |
|---|---|
| `/help` | Lists the commands |
| `/new`, `/clear` | Starts a new conversation |
| `/model` | Lists the local models, the most used first. Pick one by its number, or type a name |
| `/model <name> [backend]` | Changes the model for this chat. The conversation goes on |
| `/model list [words]` | Lists the local models that match the words, with every size |
| `/model default <name>` | Saves the model that loop starts with |
| `/permission [mode]` | Shows or sets what the agent may do. loop keeps it |
| `/thinking [mode]` | Shows or sets how much the model reasons: `none` to `xhigh`, or `auto`. loop keeps it |
| `/context [size]` | Shows or sets the context of the model, such as `32k`. loop keeps it |
| `/judges [on\|off]` | Judges review each answer before it shows. loop keeps it |
| `/compact` | Makes the conversation shorter: a summary from the model takes the place of the older turns, and the last 3 turns stay. Needs a kdeps newer than 3.47.0 |
| `/plan [on\|off]` | With `on`, the agent writes a plan for each request and then does the work. loop keeps it |
| `/plan <request>` | Gets a plan for one request, then the work |
| `/memory` | Shows what the agent remembers about this folder. `show NAME` and `search WORDS` too |
| `/session` | Lists the conversations of this folder. Pick one by its number to continue it |
| `/session list`, `/session load <id>` | Lists them, continues one by its id |
| `/history` | Shows this conversation again |
| `/copy` | Copies the last answer to the clipboard |
| `/editor` | Opens `$EDITOR` to write a long request |
| `/tools`, `/status` | Show the tools, and the folder, model and conversation |
| `/skills` | Lists the skills that the agent can use |
| `/<skill> [words]` | Uses that skill for a request, such as `/review the last commit` |
| `! make test` | Runs a shell command and gives its output to the agent |
| `!! git status` | Runs a shell command and tells the agent nothing |
| `@file.txt` in a request | Puts the text of that file in the request |
| `@shot.png`, `@report.pdf` | Attaches a picture, or a PDF, Word, Excel or PowerPoint file. The model needs to read pictures for a picture |
| A paste of several lines | Shows as one `@paste:<id>` on the line and goes to the agent as one request. Not on Windows yet |
| A line that ends with `\` | Goes on in the next line |
| Ctrl+C | Stops an answer. Two on an empty prompt leave |
| Tab, Up, Ctrl+R | Completes a command, repeats a line, searches the earlier lines |

While the agent works, one line shows the time and the last words that the model wrote. The answer then shows as formatted text: headings, lists and code in color. `NO_COLOR=1` turns the colors off. After an answer that took more than 10 seconds the terminal rings; `LOOP_NOTIFY=off` stops that.

loop keeps one conversation for each folder. The next `loop` in the same folder continues it, in the terminal and in the window. `loop --new` starts another one, and `loop --resume` lets you pick an earlier one.

With `--mode ask` or `/permission ask`, loop asks before each call that changes something: `Run write_file path=new.txt? [y/N]`. Only `y` allows it. The window shows the same question with the buttons Allow and Refuse.

A long conversation fills the context of the model. kdeps makes it shorter by itself when it does not fit any more, and `/compact` does it when you say so. An older kdeps cannot do it on request: `/compact` then says so, and the rest of loop works as before.

With `/plan on`, a request of 3 words or more becomes two requests: first the agent reads and writes a numbered plan, then it does the work. You see the plan before the work starts, and Ctrl+C stops it there. The plan is an instruction to the model, not a lock: use `--mode ask` when no file may change without your yes.

`loop --plain` uses the prompt of kdeps in place of this one.

### Skills

A skill is a markdown file that tells the agent how to do one kind of work. loop finds skills in `~/.kdeps/skills`, in `~/.agents/skills`, in `.kdeps/skills` of the folder, and in the paths of `skills:` in the settings. loop only reads them.

```markdown
---
name: review
description: How to review Go code. Use it when the user asks for a review.
---

Check the error handling first. ...
```

Save this as `~/.kdeps/skills/review/SKILL.md`. The agent sees the name and the description of each skill, and reads a skill in full when a request needs it. `/review the last commit` gives the skill to the agent with the request. The terminal and the window both have the skills; the `/<skill>` command is in the terminal.

### Where loop keeps its files

loop writes nothing into your folder. `loop workspaces` lists each folder that loop has worked on with the place of its files:

```text
$ loop workspaces
/home/me/my-project
  kept in    /home/me/.config/loop/workspaces/my-project-3f9a1c2e
  last used  2026-12-29 18:31
```

That place has the workflow that kdeps runs (`terminal/`, `window/`), your chats as loop shows them (`transcripts/`), and `state.json` with the folder and the current conversation. `loop doctor` shows the place for the current folder.

### The window

`loop window` opens a page that loop serves on your computer, in a window of its own when Edge, Chrome or Chromium is installed, and in your browser when not. It shows the answer while the model writes it and one line for each tool call. Click the folder name to work on another folder. loop leaves when you close the window.

The page answers only on `127.0.0.1`, and only to the window that loop opened: each run has a secret that the page sends with every request.

## Choose the model

By default loop asks kdeps to choose (`auto`): a model of your kdeps settings, or the model of a provider whose key is set. When kdeps has none, it would answer with PyBot, a rule-based chatbot that cannot read or change files. So on the first start loop asks you for a model and keeps your answer:

```text
loop has no model yet.
  1. qwen3.5:4b   runs on this computer, calls tools, 3.9 GB download
  2. ministral3   runs on this computer, calls tools, 3.2 GB download
Or type another name.
```

kdeps downloads a local model the first time. A cloud model, such as `claude-sonnet-5-5`, needs its key in the settings of kdeps (`kdeps config --edit`). `loop --model NAME` and `model:` in the settings file do the same without the question. When kdeps cannot start the model, for example because the download failed, loop says why.

```bash
loop --model ministral3
loop --model MODEL --backend anthropic   # a cloud model, by the name of the provider
```

Keys of cloud providers go in the settings of kdeps (`kdeps config`), not in loop.

## What the agent may do

| `--mode` | The agent can |
|---|---|
| `read-only` | Read and search files |
| `ask` | Do everything, and ask you before each call that changes something |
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
thinking: ""             # none, minimal, low, medium, high, xhigh or auto. Empty leaves it to kdeps
contextLength: 0         # context of the model in tokens. 0 leaves it to kdeps
judges: false            # judges review each answer
plan: false              # the agent writes a plan before it works
tools: [read_file, edit_file, write_file, list_files, search_local, bash_exec]
skills: []               # more folders of skills, or single skill files
instructions: |          # goes to the model with each request
  Use tabs in Go files.
kdeps: ""                # path of the kdeps program. Or LOOP_KDEPS, --kdeps
```

`LOOP_HOME` moves the settings and the state of loop to another folder.

## How it works

```text
loop  ->  writes workflow.yaml + resources/agent.yaml for the folder
      ->  starts kdeps run on it, with the folder as the workspace

terminal:  kdeps serves an API on 127.0.0.1, loop owns the prompt and passes requests on
window:    the same API, and loop serves the page
pipe:      each line goes to kdeps run, the answers come back on stdout
```

loop writes the workflow under its settings folder, in `workspaces/<folder>-<hash>/`, on each start. kdeps stores the conversation, the memory notes and the models. To see or change the agent itself, read `internal/agent/templates/`: it is plain kdeps YAML.

## Build

```bash
make build     # ./loop
make test
make windows   # dist/loop.exe and dist/loop-window.exe
```

A tag `v*` starts the release: [GoReleaser](https://goreleaser.com) builds loop for Linux, macOS and Windows, on amd64 and arm64, with `.deb`, `.rpm`, `.apk` and Arch packages, an SBOM for each archive and a signed `checksums.txt`. The archive names have no version (`loop_linux_amd64.tar.gz`), because the install scripts download them from the latest release. Homebrew, Scoop, winget and AUR are published when their secrets are set: `RELEASE_TOKEN` (push to `kdeps/homebrew-tap` and `kdeps/scoop-bucket`), `WINGET_TOKEN` and `AUR_KEY`. `make snapshot` builds the same files into `dist/` without a release.

## License

Apache 2.0. See [LICENSE](LICENSE).
