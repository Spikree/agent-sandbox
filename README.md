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
- **Secrets in the project:** files such as `.env` and `*.pem` are hidden. Most dev
  servers need `.env`, so contain asks once per project whether to show it.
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
- **Your claude.ai connectors work inside the lock.** If you connected your mail or
  Google Drive on claude.ai, the agent can use them. contain only guards this Mac.
- **Hiding goes by file name.** A password in `config.json`, or in the git
  history, is not hidden.
- **The agent can change capitals in a file name,** such as `Pay.java` to `pay.java`,
  even if the file is hidden or read-only. macOS does not ask the lock about that. The
  agent still cannot read or change such a file, or give it a really different name.
  Marking the files as locked in macOS might stop it, but then you could not edit them
  either while an agent runs, and they could stay locked after a crash.
- **Code the agent writes is not locked when you run it.** If you run its
  `package.json` scripts, Makefile or tests in a normal terminal, they can do
  anything you can. Review changes first, especially small ones in odd places.
- **A nested git repository can be a trap.** The agent can prepare one elsewhere and
  move it into the project, as a new folder or in place of an old one. Its hooks or
  settings can run a program when you use git in there, and sometimes when you use
  git in the main folder. contain lists new repositories when the session ends, not
  before, so do not use git in the project outside contain while an agent runs.
- **Undo does not cover everything.** `contain undo` puts files back, but not
  commits, pushes, databases, or [what it does not save](#undo). Still use git and
  push often.
- **It still sees** your computer's network name, your user name, the macOS
  version, the Mac model, and your IP address through the sites it uses.
- **It only covers agents started with contain.** Not the Claude desktop app,
  editor extensions, or plain `claude`.
- **It relies on `sandbox-exec`,** which Apple calls deprecated. If Apple removes
  it, contain refuses to start rather than running unprotected. A flaw in macOS
  itself could also break the lock.

### Things that will not work inside the lock

- Docker, `git push` with your login, `brew install` and `/tmp`, unless you switch them on
  under [risky options](#risky-options)
- Making or cloning a git repository in a folder inside the project. See
  [below](#repositories-in-subfolders)
- Git worktrees whose main repository is elsewhere
- Your installed Chrome. It needs a macOS service that can start other apps. Playwright's own browser works
- Go programs built with Go 1.26 or older cannot download

Xcode and the iOS simulator have not been tested.

### Repositories in subfolders

`git init` works in the project folder itself, but `git init demo` says "Operation not
permitted". A repository can hold programs that run when *you* use git there, outside
the lock. If the agent needs one:

- **Make it yourself (best).** Run `git init demo` in a normal terminal. The agent can
  then add files, commit and make branches in `demo`. It cannot change the settings of
  that repository, so run commands like `git remote add` there yourself too.
- **For a short time, such as in a test,** the agent can make one in its own temporary
  folder. That always works.
- **Allow it for this project.** Put this in `contain.toml`, above the first
  `[section]`, and start again. contain asks you to confirm it.

  ```toml
  unprotect = ["**/.git/hooks", "**/.git/config", "**/.git/config.worktree", "**/.git/commondir", "**/.git/modules"]
  ```

  This unlocks **every** repository in the project, also the main one. An agent that was
  tricked could leave a program there that runs the next time you use git.

## Commands

```
contain claude [...]      start Claude Code in this folder, locked
contain init              only make contain.toml, or add settings that are new to it
contain status            show what an agent can and cannot reach here
contain check             test the lock without starting an agent
contain allow <site>      approve a site for this folder
contain disallow <site>   take that back
contain show <file>       let an agent read a hidden file here, e.g. .env
contain hide <file>       hide a file from agents here, e.g. customers.csv
contain port <number>     let an agent use another program, e.g. a database
contain unport <number>   take that back
contain changes           list the files the last session changed
contain undo              put everything back to before the last session
contain undo src/app.js   put back one file or folder
contain undo 3            go back to before session 3
contain redo              take back the last undo
contain history           list the saved sessions
contain log               show contain's messages and the connections made from this folder
contain config            open the settings file
```

The first time, use `/login` inside Claude and open the address it shows in your
browser. The login is kept in `~/.contain`, apart from your normal one.

## Settings

There are two files. contain makes both at the first start, and they change nothing
until you edit them:

- **`contain.toml` in the project** says what this project needs, like a Dockerfile
  does for Docker. Keep it in git to share it. To set the rules before an agent
  starts for the first time, run `contain init` and edit the file.

  After an update of contain your file keeps working as it is. To see settings that
  are new, run `contain init` again: it shows what is missing and offers to add it,
  as comments, without touching your own lines.
- **`~/.contain/config.toml`** holds your defaults for every project.

### Project settings

```toml
# contain.toml
allow_sites = ["registry.npmjs.org"]
read_only = ["src/billing.ts", "src/payments"]
hide = ["customers.csv"]
local_ports = [5432]

[risky]
docker = true
```

`contain hide` and `contain show` edit this file for you, and the last one you ran
counts. They keep your comments and layout. What `contain.toml` says about a file wins
over the general lists and over what you answered at an earlier start. If `contain.toml`
is in git, others can see the names of the files you hide, but not what is in them.

It can hold everything the `[projects."..."]` block below can. The agent can read
the file but not change it. contain reads it at the start. If you change it while an
agent runs, a notification reminds you to restart. If you miss it, it is also in
[`contain.log`](#messages).

A project you downloaded can bring its own `contain.toml`, so contain does not
simply trust it. Stricter settings need no approval. Settings that give the agent more
than your own defaults are listed when you start it, and count only after you say
yes. It asks again if the file asks for something new, and tells you if the file
stops protecting something it did before.

### Your defaults

`~/.contain/config.toml` is made the first time you run contain. It is outside the lock, so an agent cannot change it. A
setting contain does not recognise stops the start instead of being ignored.

```toml
unknown_sites = "ask"         # "ask", "block" or "allow" (every site)

[files]                       # these lists replace the defaults
hide = [".env", ".env.*", "*.pem"]
show = [".env.example"]
protect = ["**/.git/hooks", "**/.git/config", ".vscode"]
read_only = []                # your own files the agent may read but not change

[features]                    # all on by default
git_setup = true
git_identity = true
remember_choices = true
go_downloads = true
local_servers = true
home_tools = true
home_network = true

[risky]                       # all off by default
# docker = true
# git_push = "ask"
# brew_install = "ask"
# shared_tmp = true

[projects."/Users/me/code/my-app"]
risky.git_push = "ask"        # any risky option, for this project only
features.git_setup = false    # any feature, for this project only
allow_sites = ["registry.npmjs.org"]
read_only_folders = ["/Users/me/code/shared-lib"]
show = [".env.test"]
read_only = ["src/billing.ts", "src/payments"]   # added to the list above
unprotect = [".vscode"]
pass_env = ["NODE_ENV"]
local_ports = [5432]
```

### Risky options

These reach outside the project folder, so they are off until you switch them on.
contain reminds you at every start while one is on. Prefer switching them on for
one project.

- **`git_push`**: push and pull with your saved https git login, also for remotes
  that use ssh. contain adds the login outside the lock, so the agent never sees
  it, and asks once for each repository. `"ask"` also asks before every push and
  shows the branches. `"allow"` does not. The agent can then overwrite or delete
  branches, publish your code in that repository, and start what runs there after
  a push. Git LFS and signed pushes do not work.
- **`brew_install`**: contain runs `brew install` for plain package names, with
  `"ask"` or `"allow"`. Apps (casks), options and addresses are refused. The
  programs run outside the lock and stay on your Mac.
- **`shared_tmp`**: opens `/tmp`. The agent can then read, change and delete other
  programs' files there. If one of them trusts such a file, the agent may be able
  to run commands outside the lock. Sockets there, such as those of tmux and
  databases, stay closed.

- **`docker`**: `true` lets the agent use your Docker as you do. **A hostile agent
  can then get around the lock**: a container can be given any folder on your Mac,
  and its connections are neither asked about nor logged. The agent does not get
  your saved registry logins.

Pushes and installs are listed in `contain log`.

### Messages

`contain.log` in the project holds what contain told you during its sessions, such as
warnings, what changed, and notifications you may have missed. `contain log` shows the
same together with every connection, from a copy outside the project.

The agent cannot change `contain.log`, and cannot read it unless you run
`contain show contain.log`. Git leaves it out in this copy of the repository
(`.git/info/exclude`), once the agent has used git there. Commands inside the lock that
read every file, like `cp -r`, `npm pack` or `docker build`, report an error for it.
Outside the lock such commands include it, with the path of your project in it. If you
publish the project, add `contain.log` to `.gitignore` and `.dockerignore`.

### Undo

contain saves your files before and after each session, in its own folder on this
Mac. The agent cannot reach the copies, and your git is not involved.

`contain undo` lists what it will do and asks first. It puts back only the files
that changed during the session, so work you did in other files since then stays.
If you edited one of the same files, it tells you. `contain redo` takes an undo
back, until the next session starts.

An undo is never left half done. contain writes down what it is about to do first,
as databases do. If it is killed or the power goes in between, it finishes the job
the next time you start a session or run `contain undo`.

Not saved, so not put back:

- `.git` folders, so commits and branches stay as they are
- files that are hidden from the agent, such as `.env`
- folders in `skip`, such as `node_modules`, and files above `max_file`
- folders above 500 MB, unless you say yes when contain asks

contain cannot tell who changed a file. What you or another program change while an
agent runs counts as part of that session. If contain was killed during a session,
so does what changes until you next start one.

```toml
[undo]
enabled = true
keep = 10             # sessions
max_file = "50MB"
skip = ["node_modules", "data"]   # replaces the usual list
```

### Read-only files

`read_only` is for code the agent must not touch. A plain name counts anywhere in
the project, a path counts from the project folder, and a folder covers all it
holds. The agent can still read these files.

So `"Main.java"` covers every `Main.java`, and the agent cannot create one in a new
folder either. `"/Main.java"` covers only the one in the project folder itself.

Starting with the project's own name works too: in a project folder called `shop`,
`shop/pay.ts` means `pay.ts`, unless there is a folder `shop` inside it. The same
goes for `hide` and undo's `skip`, but not for `show`.

A file can have a second name on the disk (a hard link). If the agent could write
there, contain locks that name too, for `read_only` and for hidden files.

It protects the files on disk, not your git history: the agent can still commit a
different version of a file, which you would get by checking out or merging that
commit. contain tells you when the session ends if git holds another version of a
protected file, in a branch, the stash or what is ready to commit. It does not look at
tags, downloaded branches or repositories in subfolders. It also cannot stop the agent
from writing a new file and making other code use that instead. Git commands inside
the lock that need to change such a file, like switching branches, will fail.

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
- **`local_servers`**: dev servers, tests and browsers work on `localhost`, on any
  port. Ports that your other programs were using when the session started are
  closed, and so are common database and remote-control ports. `contain port 5432`
  opens one. A program you start *during* a session can be reached by the agent
  unless it uses one of those.
- **`home_tools`**: tools in your home folder, such as `nvm`, `pyenv` and `cargo`,
  can be run but not changed. Only their program folders are shared.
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
