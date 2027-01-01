# The harbour command

Deploy the folder you are in, without git or a ZIP file.

```sh
curl -fsSL https://harbour.example.com/cli/install.sh | sh
harbour login https://harbour.example.com
cd my-project
harbour deploy
```

Use the address of your own dashboard. It serves the command itself, so it
always matches your Harbour; run the installer again after an update. **Account,
Command line** shows these lines ready to copy, and has the downloads for
Windows. The installer puts `harbour` in `~/.local/bin`; set
`HARBOUR_INSTALL_DIR` for another folder.

## Commands

| Command | What it does |
| --- | --- |
| `harbour login <address>` | Sign in through the dashboard |
| `harbour deploy` | Deploy this folder and follow the deployment |
| `harbour logs` | Follow what the project prints |
| `harbour open` | Open the project in the browser |
| `harbour projects` | List your projects |
| `harbour link [project]` | Connect this folder to a project that exists already |
| `harbour whoami`, `harbour logout`, `harbour version` | |

## Signing in

`harbour login` opens the dashboard, where you sign in as usual and approve the
request. Check that the page shows the same code as your terminal. Without a
browser, for example over SSH, open the address it prints on any computer.

The command gets a sign-in of its own, kept in `~/.config/harbour/config.json`
(`~/Library/Application Support/harbour` on macOS, `%AppData%\harbour` on
Windows). It can only be used for projects, even if you are an administrator, and ends
after 90 days without use (**Admin, Sign-in**). You can also end it under
**Account**.

## Deploying

The first time, `harbour deploy` asks for a name and an address and creates the
project. It remembers the project in `.harbour.json`, which holds no secrets, so
you can commit it. In a script, use `harbour deploy --name my-project`; it ends
with an error if the deployment fails. `--detach` does not wait for the result.

What is uploaded:

- In a git repository: every file that is not ignored, including changes you
  have not committed.
- Otherwise: everything except `.env` files and folders such as `node_modules`.

Links that lead out of the folder are left out. Set the variables from your
`.env` file under **Variables** in the dashboard.

A project that deploys from GitHub or another repository can be deployed from a
folder too. Its next push replaces what you deployed.
