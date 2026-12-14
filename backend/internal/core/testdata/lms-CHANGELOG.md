# Changelog

## [0.4.0](https://github.com/nayanjaiswal1/lms/compare/v0.3.0...v0.4.0) (2026-11-19)


### Features

* **frontend:** infinite scroll for cursor lists ([#392](https://github.com/nayanjaiswal1/lms/issues/392)) ([bcfdfe0](https://github.com/nayanjaiswal1/lms/commit/bcfdfe0e7e987885fd6fbf24cc80c75d3450aa70))


### Bug Fixes

* **assessment:** read question content from question_versions ([#388](https://github.com/nayanjaiswal1/lms/issues/388)) ([eefc204](https://github.com/nayanjaiswal1/lms/commit/eefc204fd411ee3eaf86f820ab8145f3da822645))
* **mcpconnect:** cast activity log cursor id to bigint ([#393](https://github.com/nayanjaiswal1/lms/issues/393)) ([2471ecc](https://github.com/nayanjaiswal1/lms/commit/2471ecc0b2262a063c7d8455945abc6cda50c512))

## [0.3.0](https://github.com/nayanjaiswal1/lms/compare/v0.2.0...v0.3.0) (2026-11-14)


### Features

* **algo-visualizer:** single-viewport dashboard, custom code, Python classes and type hints ([#245](https://github.com/nayanjaiswal1/lms/issues/245)) ([e08139b](https://github.com/nayanjaiswal1/lms/commit/e08139b33a8cdd6039e98f602847e3e1e5f4fe21))
* **auth:** multi-account switcher (add, switch, remove) ([#206](https://github.com/nayanjaiswal1/lms/issues/206)) ([f57f0b3](https://github.com/nayanjaiswal1/lms/commit/f57f0b303a9b235960559cd711221bfcf18da339))
* capture device time zone and ask for recap emails after first enrollment ([#170](https://github.com/nayanjaiswal1/lms/issues/170)) ([a6643db](https://github.com/nayanjaiswal1/lms/commit/a6643db27eddcb94c7e705f3b4beb0803e4cb115))
* **ci:** restore the lab image and verify cache from private GHCR when the host was wiped ([#241](https://github.com/nayanjaiswal1/lms/issues/241)) ([b753063](https://github.com/nayanjaiswal1/lms/commit/b753063d31ddeccdbc40b3161404d7e54c8b95c0))
* **content:** fold backend notes into interview-prep-45 and advanced-python-interview ([#372](https://github.com/nayanjaiswal1/lms/issues/372)) ([b97bf50](https://github.com/nayanjaiswal1/lms/commit/b97bf501e1f7d2b4037e78de789d32864fb39a89))
* **courses:** author-written revision content with images, tables and PDFs ([#231](https://github.com/nayanjaiswal1/lms/issues/231)) ([fce9d0e](https://github.com/nayanjaiswal1/lms/commit/fce9d0e0d7d8c0c6d60a259b7a9f1ff3c2175565))
* **labs:** Django missing-index perf lab ([#361](https://github.com/nayanjaiswal1/lms/issues/361)) ([dca59d8](https://github.com/nayanjaiswal1/lms/commit/dca59d8f68123156380ba08839b0501b99f50d5b))
* **mcp:** batch progress updates, look-alike and duplicate detection ([#367](https://github.com/nayanjaiswal1/lms/issues/367)) ([7f9616e](https://github.com/nayanjaiswal1/lms/commit/7f9616e5d117541890500f7c1ff0560b86dbace5))
* **mcp:** bulk path item tools replace the single-item ones ([#243](https://github.com/nayanjaiswal1/lms/issues/243)) ([365d635](https://github.com/nayanjaiswal1/lms/commit/365d6352dfb440af9a854243103993ec9061a701))
* **mcp:** one update_problem_progress tool, batch log_mistake ([#362](https://github.com/nayanjaiswal1/lms/issues/362)) ([d5f5a40](https://github.com/nayanjaiswal1/lms/commit/d5f5a4035485c0a17ad9bd65be206e58823debae))
* **paths,digest:** progress-gated path day with pauses; digest recall/done-today ([#359](https://github.com/nayanjaiswal1/lms/issues/359)) ([cd70329](https://github.com/nayanjaiswal1/lms/commit/cd70329850d09a9a656b58de1568ee4a29243bb4))
* **paths:** day-by-day learning plans with study buddy, daily emails and AI tools ([#225](https://github.com/nayanjaiswal1/lms/issues/225)) ([9b21287](https://github.com/nayanjaiswal1/lms/commit/9b21287cff98bc40db36f3c59d4d51deac004435))
* **paths:** filter problems by the date they were solved ([#357](https://github.com/nayanjaiswal1/lms/issues/357)) ([888171b](https://github.com/nayanjaiswal1/lms/commit/888171b48c19f54e41648b746726305eaa3c0224))
* **paths:** highlight and scroll to the item you left from ([#208](https://github.com/nayanjaiswal1/lms/issues/208)) ([a2eb95d](https://github.com/nayanjaiswal1/lms/commit/a2eb95d904dc6d5c42e3b8974bd2e34c96e20b27))
* **paths:** inline notes, notes/insights views, 3-state checkbox, revision schedule redesign ([#322](https://github.com/nayanjaiswal1/lms/issues/322)) ([8bdb8d6](https://github.com/nayanjaiswal1/lms/commit/8bdb8d6cb5aaf971f358cbebc2dc7ba1d4415de0))
* **paths:** make the solved-date custom range explicit ([#358](https://github.com/nayanjaiswal1/lms/issues/358)) ([e70047f](https://github.com/nayanjaiswal1/lms/commit/e70047f8a0d61f1e3bec8c3baaab1e50b58ef847))
* **paths:** progress import/export and last-opened path (WIP) ([#178](https://github.com/nayanjaiswal1/lms/issues/178)) ([c24ca7e](https://github.com/nayanjaiswal1/lms/commit/c24ca7e69651f8a35ee2be321220cecc5a2dea7c))
* **paths:** saved mistakes in notes view, finder jump highlight, Clear filter fixes ([#369](https://github.com/nayanjaiswal1/lms/issues/369)) ([ef42ac5](https://github.com/nayanjaiswal1/lms/commit/ef42ac5fd115c7f3cc7b3c336c198207012a5b44))
* **paths:** scroll to first unsolved item on open ([#376](https://github.com/nayanjaiswal1/lms/issues/376)) ([e54fb97](https://github.com/nayanjaiswal1/lms/commit/e54fb97494969d9dd1a1cc7f9a1ea4757d664faf))
* **paths:** user-authored paths, AI roadmap hardening, reminders ([#214](https://github.com/nayanjaiswal1/lms/issues/214)) ([6f5b769](https://github.com/nayanjaiswal1/lms/commit/6f5b769cc727d0863fbf5d7254b01ce1a65ac463))
* **platform:** change a student's pricing tier ([#193](https://github.com/nayanjaiswal1/lms/issues/193)) ([4b3d667](https://github.com/nayanjaiswal1/lms/commit/4b3d6677cb7ed328d18ed2ccb01dd047de0fc271))
* **review:** MCQ mode + stored review answers ([#375](https://github.com/nayanjaiswal1/lms/issues/375)) ([dd38901](https://github.com/nayanjaiswal1/lms/commit/dd38901fd4494b4a0ae9f6844bd55b8d7f1b01fe))
* **settings:** one-line AI setup prompt and onboarding pill for the MCP connector ([#179](https://github.com/nayanjaiswal1/lms/issues/179)) ([4d5c01c](https://github.com/nayanjaiswal1/lms/commit/4d5c01c4f68752de137dce551c6d6d7e7eebd324))
* top-bar search, Teaching hub, group Manage dialog with roles, null-list fix ([#207](https://github.com/nayanjaiswal1/lms/issues/207)) ([f110147](https://github.com/nayanjaiswal1/lms/commit/f1101477bce885b54c7aee33bd9a86f927ab7fa9))
* **ui:** dashboard course/path links, searchable lesson language picker ([#368](https://github.com/nayanjaiswal1/lms/issues/368)) ([c8a2725](https://github.com/nayanjaiswal1/lms/commit/c8a2725c39271bf8eb3b390219f82e93d0d504f3))
* **ui:** infinite scroll for cursor-paginated lists ([#204](https://github.com/nayanjaiswal1/lms/issues/204)) ([4aba129](https://github.com/nayanjaiswal1/lms/commit/4aba12939ba4b08e4c271dab06c13912e78afde3))


### Bug Fixes

* **accounts:** one loading state when switching accounts ([#347](https://github.com/nayanjaiswal1/lms/issues/347)) ([ceada77](https://github.com/nayanjaiswal1/lms/commit/ceada77bcd230688bf09024f43a0206ae03c5d93))
* **auth:** cap unauthenticated auth bodies and bound credential field lengths ([#254](https://github.com/nayanjaiswal1/lms/issues/254)) ([aae76fd](https://github.com/nayanjaiswal1/lms/commit/aae76fd7ee831bdfe9919b53cd3e82647598e686))
* **auth:** Google sign-in 'Session token missing' and stale login error ([#205](https://github.com/nayanjaiswal1/lms/issues/205)) ([aec6c6e](https://github.com/nayanjaiswal1/lms/commit/aec6c6e1ab4abd02b6d11354c148aa770117cc85))
* **auth:** harden sessions, revocation, config and headers ([#175](https://github.com/nayanjaiswal1/lms/issues/175)) ([aa712f7](https://github.com/nayanjaiswal1/lms/commit/aa712f7b3b10f63ffec8323fe8407497033bf893))
* **ci:** fall back to the k3s host when the BUILD_AGENT node is offline or has no Docker ([#239](https://github.com/nayanjaiswal1/lms/issues/239)) ([3076b9c](https://github.com/nayanjaiswal1/lms/commit/3076b9c8a577225bad674ea0a075c1e9bcc91bb1))
* **ci:** fetch openvscode-server through the GitHub API asset URL ([#319](https://github.com/nayanjaiswal1/lms/issues/319)) ([4e8822f](https://github.com/nayanjaiswal1/lms/commit/4e8822f6dda4d05828e81227e0c72a2ae3293e4d))
* **ci:** ghcr login failure no longer fails Lab artifacts ([#363](https://github.com/nayanjaiswal1/lms/issues/363)) ([a541c75](https://github.com/nayanjaiswal1/lms/commit/a541c75c9745b1523cfb82b516038a700729d40f))
* **ci:** retry a failing lab recipe once before failing Lab artifacts ([#235](https://github.com/nayanjaiswal1/lms/issues/235)) ([88484e1](https://github.com/nayanjaiswal1/lms/commit/88484e12d42e8deccefe027340dadb87e134a783))
* **ci:** retry every remaining lab-image download ([#320](https://github.com/nayanjaiswal1/lms/issues/320)) ([017fff4](https://github.com/nayanjaiswal1/lms/commit/017fff472032a0658a8317db64f8183c71949839))
* **ci:** retry GitHub release downloads in lab-docker images ([#317](https://github.com/nayanjaiswal1/lms/issues/317)) ([cd875b0](https://github.com/nayanjaiswal1/lms/commit/cd875b07cd2779f21a010d938d1223a067258f75))
* **ci:** retry the GHCR lab state push once so a transient unknown blob never skips the cache ([#244](https://github.com/nayanjaiswal1/lms/issues/244)) ([4f887a7](https://github.com/nayanjaiswal1/lms/commit/4f887a7f0c9b5b9f7502a0174f4c7c0881632be3))
* **ci:** retry the pre-deploy pg_dump when the kubectl exec stream is reset ([#365](https://github.com/nayanjaiswal1/lms/issues/365)) ([c60246d](https://github.com/nayanjaiswal1/lms/commit/c60246d22aba66cb08a4193281d72bf89521971e))
* **ci:** run lab artifacts and backend tests on the laptop agent ([#352](https://github.com/nayanjaiswal1/lms/issues/352)) ([301c3b9](https://github.com/nayanjaiswal1/lms/commit/301c3b9d6e9fe8cfcea289090259e9c047be3ed9))
* **ci:** run Lab artifacts on built-in against the shared verify cache so unchanged labs never re-verify ([#240](https://github.com/nayanjaiswal1/lms/issues/240)) ([5b6b22f](https://github.com/nayanjaiswal1/lms/commit/5b6b22f4fa942ec0ebe3afb2883ef459fd74f7a9))
* **ci:** serialise ensure-go installs; treat a toolchain without compile as missing ([#364](https://github.com/nayanjaiswal1/lms/issues/364)) ([7347fb1](https://github.com/nayanjaiswal1/lms/commit/7347fb13a451aff0d7628a94000ec1ae9314e589))
* **ci:** take hadolint from Docker Hub instead of GitHub releases ([#318](https://github.com/nayanjaiswal1/lms/issues/318)) ([601da1f](https://github.com/nayanjaiswal1/lms/commit/601da1fb1d851e85597fabd5f63ee07aba546b93))
* cursor-paginate unbounded lists and stop signed-in redirects ([#200](https://github.com/nayanjaiswal1/lms/issues/200)) ([60d733f](https://github.com/nayanjaiswal1/lms/commit/60d733fb4118e8d0f9fa8bb05f1253f9ffabcb6c))
* **dashboard:** courses-only learner view uses full width ([#377](https://github.com/nayanjaiswal1/lms/issues/377)) ([f0a65ab](https://github.com/nayanjaiswal1/lms/commit/f0a65ab837c3d5b6da6340c4a4501c897c219377))
* **deploy:** back up the database before migrating on remote k3s deploys ([#192](https://github.com/nayanjaiswal1/lms/issues/192)) ([2f7ad94](https://github.com/nayanjaiswal1/lms/commit/2f7ad94c95242005d2687aefc024767145b94be0))
* **deploy:** default optional EMBED_API_KEY to empty ([#371](https://github.com/nayanjaiswal1/lms/issues/371)) ([e7b0945](https://github.com/nayanjaiswal1/lms/commit/e7b09450e168cea11e3dd50ea61cc1278e2d87a8))
* **email:** render digest markup as styled HTML ([#351](https://github.com/nayanjaiswal1/lms/issues/351)) ([263a28a](https://github.com/nayanjaiswal1/lms/commit/263a28ad48e1b292d3f4597915f4f819c54b8e68))
* **k8s:** default SMTP_HOST to Brevo ([#189](https://github.com/nayanjaiswal1/lms/issues/189)) ([b244ee7](https://github.com/nayanjaiswal1/lms/commit/b244ee7d4d300e48adb142c67b1e5b58c701c8cc))
* **lab-debug:** pin kombu so Celery 5.4 works with redis-py 5.2.1 and drop the useless verify retry ([#236](https://github.com/nayanjaiswal1/lms/issues/236)) ([a892208](https://github.com/nayanjaiswal1/lms/commit/a8922087bc08c41daa7dacd4f198d5eaaf088cc6))
* **labs:** build lab images on ubuntu 26.04; fix opsalert test ([#278](https://github.com/nayanjaiswal1/lms/issues/278)) ([0c70d1e](https://github.com/nayanjaiswal1/lms/commit/0c70d1e3c853278af0bcacdac80efdb5449b7954))
* **labs:** bump dj.shop block to 1.0.1 so seed and lab import pass ([#356](https://github.com/nayanjaiswal1/lms/issues/356)) ([4b67e5f](https://github.com/nayanjaiswal1/lms/commit/4b67e5f67397bf5e0493dcb56c37d067493597d3))
* **labs:** bump drifted fa/re/fs lab blocks to 1.0.1 so seed passes ([#366](https://github.com/nayanjaiswal1/lms/issues/366)) ([d90073e](https://github.com/nayanjaiswal1/lms/commit/d90073e3f185876080871647b6b1f500ca1b79ce))
* **labs:** bump redis for kombu 5.7, add local lab verify script ([#321](https://github.com/nayanjaiswal1/lms/issues/321)) ([f96addc](https://github.com/nayanjaiswal1/lms/commit/f96addcaee51b24776b21eba4f502831f39b18d1))
* **labs:** harden labproxy terminal websocket lifecycle ([#355](https://github.com/nayanjaiswal1/lms/issues/355)) ([af89af0](https://github.com/nayanjaiswal1/lms/commit/af89af00db62ee03eec538ec3213226f9a9556b6))
* **labs:** make lab verify pass on python 3.14 ([#315](https://github.com/nayanjaiswal1/lms/issues/315)) ([def90da](https://github.com/nayanjaiswal1/lms/commit/def90dadeff97fa5d13274a4025869bb28595fb3))
* **labs:** session-leak block closes the session on non-HTTP errors ([#353](https://github.com/nayanjaiswal1/lms/issues/353)) ([0cf69c1](https://github.com/nayanjaiswal1/lms/commit/0cf69c1e7e9ffddd80749b9c0a596f20a8553e2b))
* **landing:** 'Go home' on error pages forgets the failed last-visited page ([#184](https://github.com/nayanjaiswal1/lms/issues/184)) ([6fb0d6e](https://github.com/nayanjaiswal1/lms/commit/6fb0d6e3135c0c8abc09a8ec63a1250e73e0ec91))
* **landing:** forget a 404 page so 'last visited' never lands on it ([#183](https://github.com/nayanjaiswal1/lms/issues/183)) ([52140a7](https://github.com/nayanjaiswal1/lms/commit/52140a797122dc00d536042d1f25dc69ab3c05cc))
* **landing:** no landing flash for signed-in visitors ([#230](https://github.com/nayanjaiswal1/lms/issues/230)) ([e849ba6](https://github.com/nayanjaiswal1/lms/commit/e849ba648e9f2109b17422ce3e4b490559185c34))
* **landing:** stop signed-in landing/last-visited redirect loop ([#238](https://github.com/nayanjaiswal1/lms/issues/238)) ([59b2338](https://github.com/nayanjaiswal1/lms/commit/59b23385b4ecd38f076b24574042780705032755))
* **mcp:** keep the Claude connection when a refresh response is lost or refreshes race ([#242](https://github.com/nayanjaiswal1/lms/issues/242)) ([b7b8650](https://github.com/nayanjaiswal1/lms/commit/b7b8650c3f869c39229f439691557898889ed93d))
* **mcp:** serve agent-setup.md as text/plain so ChatGPT can read it ([#212](https://github.com/nayanjaiswal1/lms/issues/212)) ([efc2895](https://github.com/nayanjaiswal1/lms/commit/efc2895d272f816b98d70f6c130f57c413b6545c))
* **mcp:** survive deploys, keep logs, bulk disconnect ([#381](https://github.com/nayanjaiswal1/lms/issues/381)) ([1a8f98d](https://github.com/nayanjaiswal1/lms/commit/1a8f98dd4c49b1ab1c0d0044eeff47d931b6587e))
* **mistakes:** persist sub_topic, skip non-uuid audit target_id ([#382](https://github.com/nayanjaiswal1/lms/issues/382)) ([1220470](https://github.com/nayanjaiswal1/lms/commit/12204704e4ba47eeebbc5499d81a6986215e324f))
* **nav:** back never leaves the platform ([#176](https://github.com/nayanjaiswal1/lms/issues/176)) ([dacc82e](https://github.com/nayanjaiswal1/lms/commit/dacc82ea24cd1d688cdb48cb3c677d6200aebb5d))
* **piston:** install package node, stop polling GitHub once runtimes exist ([#232](https://github.com/nayanjaiswal1/lms/issues/232)) ([cc9c77e](https://github.com/nayanjaiswal1/lms/commit/cc9c77e1486b03aa972b82ce7a16a118486bdfe2))
* **security:** XSS/CSP hardening (JSON-LD, sanitizer, API CSP, CORS) ([#385](https://github.com/nayanjaiswal1/lms/issues/385)) ([b856c6b](https://github.com/nayanjaiswal1/lms/commit/b856c6bb7523c43582d57c5169c530ed04600f85))
* **ui:** error retry, one mobile menu, captures search, public course catalog, AI failure write ([#167](https://github.com/nayanjaiswal1/lms/issues/167)) ([fea8a51](https://github.com/nayanjaiswal1/lms/commit/fea8a5157691801470bce6c7c702851bdddfef45))
* **ui:** loading skeletons mirror real page layouts ([#370](https://github.com/nayanjaiswal1/lms/issues/370)) ([ac30f64](https://github.com/nayanjaiswal1/lms/commit/ac30f64896ad1cacffa7817c241d324043e258f5))
* **ui:** Segmented passes no onClick closure unless onChange is set ([#234](https://github.com/nayanjaiswal1/lms/issues/234)) ([fbc6570](https://github.com/nayanjaiswal1/lms/commit/fbc6570d4d50371b85be14fa89571e3bf7b520ee))


### Performance Improvements

* address Lighthouse findings (bf-cache, unused JS, hydration, a11y) ([#209](https://github.com/nayanjaiswal1/lms/issues/209)) ([b8dc0fb](https://github.com/nayanjaiswal1/lms/commit/b8dc0fbaf6d2fcd84313a6b10cac1abef00d1d0f))
* **mcp:** slim save-session flow ([#386](https://github.com/nayanjaiswal1/lms/issues/386)) ([5333762](https://github.com/nayanjaiswal1/lms/commit/5333762c85bcb75a8b43987e3d7f2697ca5f63d5))

