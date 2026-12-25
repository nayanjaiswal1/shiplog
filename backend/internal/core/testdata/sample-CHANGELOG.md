# Changelog

## [0.3.0](https://github.com/acme/notes/compare/v0.2.0...v0.3.0) (2026-04-06)


### Features

* **editor:** checklists in notes ([#26](https://github.com/acme/notes/issues/26)) ([b5a680d](https://github.com/acme/notes/commit/b5a680dba0edfc5bbca3cc08a6a8be90f8875f10))
* **sharing:** share a note by link ([#23](https://github.com/acme/notes/issues/23)) ([9a1f019](https://github.com/acme/notes/commit/9a1f0199c6de8a3705fe783ed1163aa8a4d99bdf))
* **trash:** restore deleted notes for 30 days ([#34](https://github.com/acme/notes/issues/34)) ([906923f](https://github.com/acme/notes/commit/906923f48675b795e01cd1f85b1809e5a937df85))


### Bug Fixes

* **editor:** cursor jumps after paste ([#27](https://github.com/acme/notes/issues/27)) ([f6d48c3](https://github.com/acme/notes/commit/f6d48c3b948aa3eac1c5592736dfbe71d67c13df))
* **export:** include tags in the zip ([#31](https://github.com/acme/notes/issues/31)) ([b4ebbb1](https://github.com/acme/notes/commit/b4ebbb1eb4fe030662a68c1aed46db76f3223123))
* **sharing:** read-only links cannot edit ([#24](https://github.com/acme/notes/issues/24)) ([6acb8da](https://github.com/acme/notes/commit/6acb8daf4beefb4d5f6b3c69a219627f1438fafb))


### Performance Improvements

* **notes:** paginate the note list ([#30](https://github.com/acme/notes/issues/30)) ([78c176d](https://github.com/acme/notes/commit/78c176d2986babf7bc1fd65895e22a49b74f55a2))

## [0.2.0](https://github.com/acme/notes/compare/v0.1.0...v0.2.0) (2026-03-03)


### Features

* **auth:** sign in with a magic link ([#17](https://github.com/acme/notes/issues/17)) ([11e2fb0](https://github.com/acme/notes/commit/11e2fb023b50dcdffcb7d7fd556494964fe40c11))
* **editor:** markdown preview ([#3](https://github.com/acme/notes/issues/3)) ([0d9afd0](https://github.com/acme/notes/commit/0d9afd03d972335b88ddc55dac318201c742a259))
* **export:** download all notes as a zip ([#21](https://github.com/acme/notes/issues/21)) ([6e0e7cd](https://github.com/acme/notes/commit/6e0e7cd51f959b2889c9515f5965992d4affd85d))
* **notes:** create and list notes ([#2](https://github.com/acme/notes/issues/2)) ([a751d06](https://github.com/acme/notes/commit/a751d0628e7b14aca6c2086fd69f378f313bc6f9))
* **search:** full-text search over titles and bodies ([#8](https://github.com/acme/notes/issues/8)) ([93191b2](https://github.com/acme/notes/commit/93191b2688c85e299bca4d232ddfae2594402a99))
* **tags:** tag notes and filter by tag ([#13](https://github.com/acme/notes/issues/13)) ([3a80574](https://github.com/acme/notes/commit/3a805745b11bffa5ea72652b0ee9d716fb0ae4ec))


### Bug Fixes

* **auth:** expire magic links after 15 minutes ([#18](https://github.com/acme/notes/issues/18)) ([6ec53ea](https://github.com/acme/notes/commit/6ec53ea26a75102f9c9ffca32546c900bfe7f75a))
* **notes:** keep line breaks when saving ([#4](https://github.com/acme/notes/issues/4)) ([f7adcf6](https://github.com/acme/notes/commit/f7adcf604689b6507c17fdc26b6c896fd2cc8a9d))
* **search:** escape quotes in the query ([#9](https://github.com/acme/notes/issues/9)) ([36ab3a8](https://github.com/acme/notes/commit/36ab3a80e62e013b6341fa56bf53bfc2607c4112))
* **tags:** trim spaces around tag names ([#14](https://github.com/acme/notes/issues/14)) ([4aab0ba](https://github.com/acme/notes/commit/4aab0ba6803d901a14d9e8d82bbfc6ab7431c7b8))


### Performance Improvements

* **search:** index note bodies ([#12](https://github.com/acme/notes/issues/12)) ([cab8795](https://github.com/acme/notes/commit/cab8795e6fcc1c43fe708931ca939a902623d577))
