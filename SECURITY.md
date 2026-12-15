# Security policy

## Supported versions

Only the latest release gets security fixes.

## Reporting a vulnerability

Please do not open a public issue. Use GitHub's private vulnerability reporting instead: on the repository, open
**Security → Report a vulnerability**. You should hear back within a week. Include steps to reproduce and the impact
you expect.

## What is in scope

harbor talks to a container engine, and access to its socket is root access to the engine's machine. harbor itself
must never do more than you ask:

- **Actions.** harbor changes the engine only on a key you press. It asks before it stops, restarts or kills a
  container, and shows what would happen before it removes anything or acts on a compose project; deleting data for
  good takes a key of its own. It never uses the engine's force options, and removes only what it listed. Anything
  that changes the engine without that, or beyond what the preview listed, is in scope.
- **Text from containers is hostile.** Container names, commands, labels, logs and health check output are chosen by
  whoever built or runs the container. Bugs where such text moves the cursor, changes colours, sets the terminal's
  title, reorders text, crashes harbor or makes it allocate without bound are in scope.
- **Recordings** (`harbor record`) hold container names, commands, labels, mounts and image names. Environment
  variable values and build arguments are redacted, as they often hold secrets; a value that reaches a recording
  anyway is in scope.
- **Secrets on screen.** Environment values that look like secrets are hidden until `v`. This is a guess from their
  names, against someone looking over your shoulder, not a protection from anyone who can use the engine.
- **Engines over SSH.** harbor runs your `ssh` with the address you gave, never anything it could read as an option,
  and reaches the remote engine through a socket in a directory only you can open. Other users of your machine
  reaching the remote engine through harbor, or harbor acting on an engine other than the one you chose, is in scope.
- **Files harbor writes** (saved logs, recordings, crash reports, the session) are readable only by you and never
  replace an existing file you named. Saved logs are stripped of escape sequences, but not of secrets a program logged.
- **Files from containers** are never unpacked: harbor shows text through the same filter as logs, and saves a file, or
  a tar of a directory, only to the new file you name. A container that makes harbor write anywhere else is in scope.
- **The shell** (`e`) runs `sh` in the container with your terminal attached; harbor must restore your terminal
  whatever the shell does.

Out of scope: what the engine itself allows anyone with socket access to do.
