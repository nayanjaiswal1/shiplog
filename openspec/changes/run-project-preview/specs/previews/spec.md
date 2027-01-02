# Previews

## ADDED Requirements

### Requirement: Start from a config file
The runner SHALL start every service in `.shiplog/preview.yml` and print a link once the public service answers.

#### Scenario: MindForge starts
- **WHEN** the user runs `up` on a MindForge folder
- **THEN** its frontend, backend, database, Redis and bucket start
- **AND** the printed link shows the login page, and signing in with a seed user works

#### Scenario: Smallest config
- **WHEN** the file has one public service and no data
- **THEN** the preview starts without creating a database, bucket or Redis

#### Scenario: Invalid config
- **WHEN** the file has an unknown key, a missing port, a cycle, a path outside the repo or an unknown `${...}` name
- **THEN** the runner prints the line and the problem, and creates nothing

#### Scenario: Missing secret
- **WHEN** the file names a secret that has no value
- **THEN** the runner names it and creates nothing

#### Scenario: A service fails to start
- **WHEN** a service exits or is not ready within its time limit
- **THEN** the runner names the service, shows its last log lines, and exits with an error
- **AND** what was created stays for inspection until `rm`

#### Scenario: Name already used
- **WHEN** `up` is run with the name of an existing preview
- **THEN** the runner refuses and changes nothing

#### Scenario: Not enough memory
- **WHEN** the preview's limits do not fit in the memory left for previews
- **THEN** the runner says how much is needed and free, and creates nothing

### Requirement: The user's folder is not changed
The runner SHALL work on a copy of the project.

#### Scenario: Files written by the preview
- **WHEN** a service writes files into its code folder
- **THEN** the user's own folder stays the same

#### Scenario: Ignored files
- **WHEN** the folder has files ignored by git, such as `.env`
- **THEN** they are not copied into the preview

### Requirement: No port conflicts
Previews SHALL be able to use the same internal ports at the same time, without publishing service ports on the host.

#### Scenario: Two previews of one project
- **WHEN** two MindForge previews run at once
- **THEN** both use port 3000 internally, and each link shows its own preview

#### Scenario: Unknown link
- **WHEN** a browser opens a name that no preview has
- **THEN** the proxy shows a "no such preview" page and contacts no container

### Requirement: Live reload
A saved code change SHALL appear without rebuilding an image or restarting the preview.

#### Scenario: Frontend edit
- **WHEN** a text on the login page is changed in the preview's code
- **THEN** the open page shows it without a manual restart

#### Scenario: Backend edit
- **WHEN** a Go file is changed in the preview's code
- **THEN** the backend rebuilds and answers with the new behaviour

### Requirement: Separate data
A preview SHALL NOT be able to read or change another preview's data.

#### Scenario: Other preview's data
- **WHEN** preview A uses its own logins to open preview B's database or bucket
- **THEN** access is refused
- **AND** A cannot reach B's Redis or services over the network

#### Scenario: Own tables
- **WHEN** a preview's backend runs a migration that changes an existing table
- **THEN** it succeeds, because the preview's login owns its tables

### Requirement: Contained services
Preview containers SHALL run without root, extra capabilities, host folders or cluster credentials, and with memory, CPU and process limits.

#### Scenario: Container settings
- **WHEN** a preview is running
- **THEN** none of its containers is privileged, runs as root, mounts a host folder or holds a Kubernetes token

#### Scenario: Reaching private addresses
- **WHEN** a process in a preview connects to the server, the local network, the Kubernetes API, another app in the cluster or the cloud metadata address
- **THEN** the connection fails, while public internet access works

#### Scenario: First moment of a pod
- **WHEN** a pod starts or wakes up
- **THEN** no code from the project or the agent runs before the network rules are confirmed to work

#### Scenario: Rules cannot be applied
- **WHEN** the runner cannot set or confirm the network rules
- **THEN** `up` stops with an explanation, unless the user turned the protection off for this machine

#### Scenario: Private package token
- **WHEN** the preview is running
- **THEN** the token used to install private packages is in no pod's environment, files or secrets

### Requirement: Other apps are safe
The runner SHALL NOT be able to change anything outside its own namespaces, and previews together SHALL stay within the memory given to them.

#### Scenario: Another namespace
- **WHEN** the runner's own account tries to change or delete a namespace it did not create
- **THEN** Kubernetes refuses it

#### Scenario: Greedy preview
- **WHEN** a preview uses more memory than its limit
- **THEN** only that preview's container is stopped, and the runner reports why

### Requirement: Complete delete
`rm` SHALL remove everything the preview created and nothing else.

#### Scenario: Normal delete
- **WHEN** the user runs `rm`
- **THEN** no namespace, pod, volume, database, login, bucket or route of that preview remains
- **AND** other previews and unrelated apps keep running

#### Scenario: Interrupted
- **WHEN** the runner is killed at any point during `up` or `rm`, and `rm` is then run
- **THEN** the result is the same as a normal delete

#### Scenario: Repeated
- **WHEN** `rm` is run again for a deleted preview
- **THEN** it reports that nothing is left and succeeds

#### Scenario: Something the runner did not create
- **WHEN** a namespace, database or bucket has a similar name but no record of the runner creating it
- **THEN** the runner leaves it alone and reports it

### Requirement: Survives a restart
Previews SHALL be usable after the runner or the machine restarts.

#### Scenario: Runner restart
- **WHEN** the runner stops and starts again
- **THEN** existing previews are listed and their links work without a new `up`
