# Tasks

Do not start until the proposal is approved. Each numbered group is one PR. A box is ticked only after its check was run.

## 0. Try the risky parts first (throwaway, in `shiplog-test` on a test k3s machine)
- [x] 0.1 Create the namespace with a 4 GB limit and network rules
- [x] 0.2 From a pod: public internet works; the server, local network, Tailscale, Kubernetes API and other apps are blocked, also in the pod's first second
- [x] 0.2b Prove that a waiting first container closes the half-second gap found in 0.2
- [ ] 0.3 Start MindForge by hand; sign in; note start time, memory and missing settings
- [ ] 0.4 Write the admission policy that keeps the runner in its own namespaces, and test it on a throwaway cluster, not on the test k3s machine
- [ ] 0.5 Delete the namespace and confirm that nothing is left
- [ ] 0.6 Go or no-go with the owner; correct the design and the MindForge example

## 1. Config
- [ ] 1.1 Read and check `.shiplog/preview.yml`, with line numbers in errors
- [ ] 1.2 Fill in `${...}`; report unknown names, missing secrets and cycles
- [ ] 1.3 Refuse paths outside the repo, including through links
- [ ] 1.4 Unit tests: smallest file, MindForge example, each error

## 2. Containers and cleanup
- [ ] 2.1 `serve`, the local record, and the commands that talk to it
- [ ] 2.2 Namespaces with limits, Pod Security, volumes and hardened pods with labels
- [ ] 2.3 `prepare` as a job; its token is gone afterwards
- [ ] 2.4 Code copy that leaves out ignored files
- [ ] 2.5 `up`, `ls`, `logs`, and `rm` that can be repeated
- [ ] 2.6 Repair on start; the runner's role and admission policy
- [ ] 2.7 Real-cluster tests: normal delete, killed after each step, other namespaces untouched and refused, pod settings

## 3. Data
- [ ] 3.1 Shared Postgres; database, login, extensions, `migrate`, `seed`
- [ ] 3.2 Shared MinIO; bucket and limited login
- [ ] 3.3 Redis pod for each preview
- [ ] 3.4 Tests: one preview cannot open another's data; a preview can change its own tables; delete leaves nothing

## 4. Links and network
- [ ] 4.1 Proxy by host name, with WebSockets and a "no such preview" page
- [ ] 4.2 Outgoing rules, confirmed before services start
- [ ] 4.3 Tests: two previews with the same ports; private addresses fail and public ones work
- [ ] 4.4 `doctor`

## 5. MindForge
- [ ] 5.1 Config and toolchain image
- [ ] 5.2 Browser check: open the link, sign in, change a frontend text and a backend answer, see both
- [ ] 5.3 Two at once, then delete one; the other still works
- [ ] 5.4 Measure start time and memory, three runs each; write the numbers in design.md
- [ ] 5.5 Search pods, volumes and secrets for the package token

## 6. Finish
- [ ] 6.1 `make check` passes; real-cluster tests run in CI
- [ ] 6.2 Review by a new AI session against the spec; a person reviews delete and network rules
- [ ] 6.3 Short usage page in `docs/`
- [ ] 6.4 Update the roadmap with what was learned
