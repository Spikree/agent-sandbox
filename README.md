# contain

Runs an AI coding agent so that it can only reach the folder you are working in.

```
cd ~/code/my-app
contain claude
```

macOS itself enforces the lock, around the agent and everything it starts. It
does not depend on the agent's own settings or permission prompts, so it is
meant to hold even if the agent, or whoever makes it, is hostile.

**Status: early prototype.** Works on macOS with the native version of Claude
Code. It has not been independently reviewed. Do not rely on it alone yet.

## What it does

- **Files:** the agent can use this folder and a private home folder of its own.
  Your other files are out of reach.
- **Secrets in the project:** files such as `.env` and `*.pem` are hidden.
- **Traps for later:** git hooks, editor tasks and agent settings in the project
  are read-only, because other programs run them outside the lock.
- **Network:** the only way out is a local proxy. New sites need your approval in
  a pop-up. Every attempt is logged, and devices on your own network need a separate yes.
- **The rest of your Mac:** Keychain, clipboard, screen, other apps, other
  programs' environment variables and the serial number are blocked.
- **Environment:** tokens in your shell are not passed on.
- **Checked every time:** before each start, contain tries to break its own lock
  with a dummy file. If that works, the agent does not start.

## What it does not do

Please read this part.

- **Everything in the folder can leave your Mac.** The agent's maker receives your
  messages and whatever the agent reads. Any site you approve can receive it too,
  and contain cannot see what is sent. To send nothing, you need a local model.
- **Hiding goes by file name.** A password in `config.json`, or in the git
  history, is not hidden.
- **Code the agent writes is not locked when you run it.** If you run its
  `package.json` scripts, Makefile or tests in a normal terminal, they can do
  anything you can. Review changes first, especially small ones in odd places.
- **A nested git repository can be a trap.** The agent can prepare one elsewhere and
  move it into a subfolder with git hooks or settings that run a program when you
  use git in there. contain warns about this when the session ends, not before.
- **It does not undo mistakes inside the folder.** The agent can delete your
  project. Use git and push often.
- **It still sees** your computer's network name, your user name, the macOS
  version, the Mac model, and your IP address through the sites it uses.
- **It only covers agents started with contain.** Not the Claude desktop app,
  editor extensions, or plain `claude`.
- **It relies on `sandbox-exec`,** which Apple calls deprecated. If Apple removes
  it, contain refuses to start rather than running unprotected. A flaw in macOS
  itself could also break the lock.

### Things that will not work inside the lock

- `git push` over HTTPS or SSH needs your login, which the agent does not have.
  Push yourself, or hand over a token with `pass_env = ["GH_TOKEN"]`
- Cloning a repository into the project, and git worktrees whose main repository
  is elsewhere
- Go programs built with Go 1.26 or older cannot download
- Dev servers, unless their port is in `local_ports` and they listen on `127.0.0.1`
  or `0.0.0.0`. The name `localhost` does not work, and Node programs cannot
  connect to a local server yet
- Tests that open a random port, and browser tests in Chrome
- Node's built-in file watching, so auto-reload may fail
- Setting up `pip` in a new Python environment
- Homebrew commands, `ps`, and tools installed in your home folder (`nvm`, `cargo`)
- Programs that insist on `/tmp`

## Commands

```
contain claude [...]      start Claude Code in this folder, locked
contain status            show what an agent can and cannot reach here
contain check             test the lock without starting an agent
contain allow <site>      approve a site for this folder
contain disallow <site>   take that back
contain log               show the connections made from this folder
contain config            open the settings file
```

The first time, use `/login` inside Claude and open the address it shows in your
browser. The login is kept in `~/.contain`, apart from your normal one.

## Settings

`~/.contain/config.toml` is outside the lock, so an agent cannot change it. A
setting contain does not recognise stops the start instead of being ignored.

```toml
unknown_sites = "ask"         # "ask", "block" or "allow" (every site)

[files]                       # these lists replace the defaults
hide = [".env", ".env.*", "*.pem"]
show = [".env.example"]
protect = ["**/.git/hooks", "**/.git/config", ".vscode"]

[features]                    # all on by default
git_setup = true
git_identity = true
remember_choices = true
go_downloads = true
home_network = true

[projects."/Users/me/code/my-app"]
features.git_setup = false    # any feature, for this project only
allow_sites = ["registry.npmjs.org"]
read_only_folders = ["/Users/me/code/shared-lib"]
show = [".env.test"]
unprotect = [".vscode"]
pass_env = ["NODE_ENV"]
local_ports = [3000]
```

### Features

These make everyday work possible without opening the lock.

- **`git_setup`**: `git init`, new branches, new remotes and tracking (`push -u`).
  The real `.git/config` stays locked. Git inside the lock uses a private copy, and
  contain carries over only settings that cannot run programs. Anything else is
  left out and shown to you at the end.
- **`git_identity`**: commits carry your git name and email. The agent can see them.
- **`remember_choices`**: keeps Claude's "don't ask again" answers for the next
  session. They are stored in `~/.contain` and never apply to Claude outside the
  lock once the session ends. While a session runs, they sit in the project's
  `.claude/settings.local.json`, so do not run plain `claude` in the same folder at
  the same time. contain watches that file and undoes anything but such answers.
- **`go_downloads`**: lets `go get`, `gh` and other programs built with Go 1.27 or
  newer check website certificates.
- **`home_network`**: asks before connecting to a device on your own network, even
  with `unknown_sites = "allow"`. `false` blocks them. This Mac itself is only
  reachable through `local_ports`.

Sites approved in the pop-up are kept in `~/.contain/approvals.json`. You can also
list sites yourself under `allow_sites`.

## Tests

```
go test ./...
```

`test/hostile` attacks the lock. Each attack runs first without the lock, to show
that it works, and then inside it. Attacks that would disturb your desktop only
run inside. `test/evilserver` plays a hostile agent maker: a fake server orders
the real Claude Code to steal a dummy file. `test/session` runs whole sessions,
including an agent that attacks git settings while git runs non-stop outside.
