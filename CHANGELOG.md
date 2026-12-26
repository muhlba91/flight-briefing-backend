# Changelog

## 1.0.0 (2026-12-26)


### ⚠ BREAKING CHANGES

* create and refresh answer 202 before the briefing exists

### Features

* add application skeleton ([0f373cc](https://github.com/muhlba91/flight-briefing-backend/commit/0f373ccd2cb7c98690131df585c8c39a2ba7156a))
* add briefing job schema ([ac5e037](https://github.com/muhlba91/flight-briefing-backend/commit/ac5e037b3d4f5b98f6907189b94f229865670afc))
* add briefing job worker ([93789e3](https://github.com/muhlba91/flight-briefing-backend/commit/93789e3224f2e72b55f649b5b7538d19c60c9425))
* add codes to error answers ([a9f47d4](https://github.com/muhlba91/flight-briefing-backend/commit/a9f47d4c3b7bffb2c524b038b1fb03d2b3babc0c))
* add database auth and profiles ([59ced11](https://github.com/muhlba91/flight-briefing-backend/commit/59ced113f4a17387b49c5341bb7ede4fbef7165a))
* add quick check briefing engine ([304201d](https://github.com/muhlba91/flight-briefing-backend/commit/304201d6a9311165bb9e6fb5d2e91a2b9fc310be))
* cache weather by report schedule; fix [#32](https://github.com/muhlba91/flight-briefing-backend/issues/32) ([1d623f2](https://github.com/muhlba91/flight-briefing-backend/commit/1d623f2c3ea5956cb1d970611e5a6a9037a3f9c8))
* cap stations; fill report gaps ([621c243](https://github.com/muhlba91/flight-briefing-backend/commit/621c243deaaa8f50048b6b90382cb2c17cb6ac20))
* check daylight over departure windows ([18146bd](https://github.com/muhlba91/flight-briefing-backend/commit/18146bd7bc5335b20f2620c38109b594d5d898d8))
* create and brief route flights; fix [#38](https://github.com/muhlba91/flight-briefing-backend/issues/38) ([ab01599](https://github.com/muhlba91/flight-briefing-backend/commit/ab01599f50e044309b1fbdacde61977e7cd65636))
* create and refresh briefings asynchronously; fix [#22](https://github.com/muhlba91/flight-briefing-backend/issues/22) ([d70efeb](https://github.com/muhlba91/flight-briefing-backend/commit/d70efeb11bdd0e1b5e5306c64f9bbae1b50a6ded))
* delete expired sessions ([cc71185](https://github.com/muhlba91/flight-briefing-backend/commit/cc7118545dedcd3855dd65f95f1f972ff760abee))
* edit ETD, aircraft, alternate; fix [#39](https://github.com/muhlba91/flight-briefing-backend/issues/39) ([cfef586](https://github.com/muhlba91/flight-briefing-backend/commit/cfef586ec5b83a8ce62edafeaab1bc61c9100dbd))
* edit flight names and descriptions; fix [#35](https://github.com/muhlba91/flight-briefing-backend/issues/35) ([3173bfb](https://github.com/muhlba91/flight-briefing-backend/commit/3173bfb415d63468195426c6b831034969fc4d2a))
* flag longer lists; clear settings ([48e6585](https://github.com/muhlba91/flight-briefing-backend/commit/48e6585a866f4e61ced603d69d13db854bcfa866))
* limit weather requests; fix [#37](https://github.com/muhlba91/flight-briefing-backend/issues/37) ([faae51a](https://github.com/muhlba91/flight-briefing-backend/commit/faae51aeffc1b57c3115ea919dda057ee8ba8d7a))
* list recent briefing runs; fix [#23](https://github.com/muhlba91/flight-briefing-backend/issues/23) ([16fda85](https://github.com/muhlba91/flight-briefing-backend/commit/16fda8544d9d6c9a0535bbed32f9be9c0494ae19))
* parse skydemon route files ([ab01551](https://github.com/muhlba91/flight-briefing-backend/commit/ab015512f2d8973a7d0149f9d0bd53a10b4bffc2))
* pause weather requests after 429; fix [#49](https://github.com/muhlba91/flight-briefing-backend/issues/49) ([3af4a81](https://github.com/muhlba91/flight-briefing-backend/commit/3af4a81d8a6ddc0a4f540c50727f52123bb8a509))
* preview skydemon routes; fix [#36](https://github.com/muhlba91/flight-briefing-backend/issues/36) ([75cfeb9](https://github.com/muhlba91/flight-briefing-backend/commit/75cfeb9895831e336562adc0d4177fd794ca8069))
* rate flights by worst aerodrome ([5811b5b](https://github.com/muhlba91/flight-briefing-backend/commit/5811b5b631b3eb5fb4d084bb803c68aa53262eb2))
* report changed profiles; fix [#33](https://github.com/muhlba91/flight-briefing-backend/issues/33) ([1a0dbd8](https://github.com/muhlba91/flight-briefing-backend/commit/1a0dbd8fed4195924f718f2acddbcdd2c7a127e0))
* run briefing jobs in serve; fix [#21](https://github.com/muhlba91/flight-briefing-backend/issues/21) ([96c5fd7](https://github.com/muhlba91/flight-briefing-backend/commit/96c5fd71a26b6b1d39355cfaeb69066a03218f03))
* store the role of findings ([10fb8fb](https://github.com/muhlba91/flight-briefing-backend/commit/10fb8fb2eff127e88407ee0cc92054745d862b4e))


### Bug Fixes

* bound database waits of briefing jobs ([aa0f02e](https://github.com/muhlba91/flight-briefing-backend/commit/aa0f02ed4c515a68a8e1407d92a3d8c1d2df31ac))
* cap future metar lines ([1f53c86](https://github.com/muhlba91/flight-briefing-backend/commit/1f53c865896414692cbd2cabbc016dc7133f6b88))
* correct validity of early briefings; fix [#30](https://github.com/muhlba91/flight-briefing-backend/issues/30) ([12578a1](https://github.com/muhlba91/flight-briefing-backend/commit/12578a1ac91d3b3d66ad235ccf8641549173c207))
* expose gaps in weather data ([050f86d](https://github.com/muhlba91/flight-briefing-backend/commit/050f86d1a1bb01e8c5af86954ea45bbf695ef8aa))
* harden seed validation and backfill ([c424be3](https://github.com/muhlba91/flight-briefing-backend/commit/c424be301c32b4fdcdbd8fff35a66340cfe861d7))
* limit transactions; check saved data; fix [#52](https://github.com/muhlba91/flight-briefing-backend/issues/52) ([fed11bf](https://github.com/muhlba91/flight-briefing-backend/commit/fed11bfe5d4fee4721a14dcdf66f1a9efa65f3b2))
* list hazards without a check; fix [#52](https://github.com/muhlba91/flight-briefing-backend/issues/52) ([25a641f](https://github.com/muhlba91/flight-briefing-backend/commit/25a641f5386de6a3e4b8e9321290da7eaff97728))
* name causes of missing reports; fix [#55](https://github.com/muhlba91/flight-briefing-backend/issues/55) ([bb09133](https://github.com/muhlba91/flight-briefing-backend/commit/bb091335bc1a46f8303188737867de8048e3bb94))
* name the cause of errors; fix [#44](https://github.com/muhlba91/flight-briefing-backend/issues/44) ([2e38f2f](https://github.com/muhlba91/flight-briefing-backend/commit/2e38f2f37006f6d4f23f2e42204732ca8b9a41df))
* never rate garbled reports green; fix [#55](https://github.com/muhlba91/flight-briefing-backend/issues/55) ([c2239b4](https://github.com/muhlba91/flight-briefing-backend/commit/c2239b4bfc645df1b2fc514ac51eaca642d80934))
* never rate unclear weather green; fix [#52](https://github.com/muhlba91/flight-briefing-backend/issues/52) ([a848165](https://github.com/muhlba91/flight-briefing-backend/commit/a84816559e37077bb75433e6c0904183412ae2d8))
* tighten sessions, logs and previews ([65f28e9](https://github.com/muhlba91/flight-briefing-backend/commit/65f28e9001994339f757ac45995d6302a34c8bbe))
* validate default etd rule ([bfafa08](https://github.com/muhlba91/flight-briefing-backend/commit/bfafa08122a31636cf6699e888ac71e75ed7b110))


### Miscellaneous Chores

* add initial repository scaffold ([824fc81](https://github.com/muhlba91/flight-briefing-backend/commit/824fc811702afabdcf0229f4f66bca36330d2792))
* **ci:** add go and trivy checks ([3c94b83](https://github.com/muhlba91/flight-briefing-backend/commit/3c94b837d989e622195519bb6cab765f970ce06d))
* **ci:** add tooling and workflows ([b14347f](https://github.com/muhlba91/flight-briefing-backend/commit/b14347f48c34e75ccb59767880cd63db2e0fbf4c))
* **ci:** harden workflows scripts and containerfile ([81f3ec9](https://github.com/muhlba91/flight-briefing-backend/commit/81f3ec9a87d5d2b1560c3d725f84ef29f0a8cd3d))
* **ci:** refine workflows and image scan ([653884d](https://github.com/muhlba91/flight-briefing-backend/commit/653884d6dc8fa0d817640ffb318811ee4d8fe7e7))
* **deps:** update dependency hadolint to v2.17.0 ([baadf32](https://github.com/muhlba91/flight-briefing-backend/commit/baadf32c46de4692f21ba3b2a9e8a5de13d8fb94))
* **deps:** update dependency rumdl to v0.4.3 ([28b6037](https://github.com/muhlba91/flight-briefing-backend/commit/28b603746f8258a1e790bf2f46676fb557e9d888))
* **deps:** update dependency rumdl to v0.4.4 ([0897679](https://github.com/muhlba91/flight-briefing-backend/commit/08976799bf78b14f3bc96117d5fee42e8fa6d2c1))
* **deps:** update dependency sqlc to v1.32.0 ([c01d3a6](https://github.com/muhlba91/flight-briefing-backend/commit/c01d3a62202f60831dfef16ef1fb1dc275243ba3))
* **deps:** update docker.io/library/golang:1.27.5-trixie docker digest to 261318a ([682640a](https://github.com/muhlba91/flight-briefing-backend/commit/682640a5a3432cd34fc5cfc2fb25cb265200d0fd))
* **deps:** update docker.io/library/golang:1.27.5-trixie docker digest to 7431b4b ([4ba88aa](https://github.com/muhlba91/flight-briefing-backend/commit/4ba88aa43fb4505c43a13e06cb80734af9ebd5a3))
* **deps:** update docker.io/library/golang:1.27.5-trixie docker digest to 9e90ede ([b600e80](https://github.com/muhlba91/flight-briefing-backend/commit/b600e804b63508506825b317e1be3aa95c0ec3d0))
* **deps:** update docker.io/library/postgres:19.0-trixie docker digest to 20b384d ([596f3a1](https://github.com/muhlba91/flight-briefing-backend/commit/596f3a1168d3287073ea080c1acdd3b6e3cad3b7))
* **deps:** update docker.io/library/postgres:19.0-trixie docker digest to a3b4811 ([9b97d6b](https://github.com/muhlba91/flight-briefing-backend/commit/9b97d6bcf766cb8d091e60fd60ef98211ec4435e))
* **deps:** update docker.io/library/postgres:19.0-trixie docker digest to f8f9045 ([e15cfa8](https://github.com/muhlba91/flight-briefing-backend/commit/e15cfa8175b00c4fb31f3b797f9725cc0ccb5571))
* **deps:** update golangci/golangci-lint-action action to v10 ([b87f9a8](https://github.com/muhlba91/flight-briefing-backend/commit/b87f9a84847c1d3e9292a25b61cc6bec1cdb69ac))
* **deps:** update googleapis/release-please-action action to v5.0.4 ([99f97a7](https://github.com/muhlba91/flight-briefing-backend/commit/99f97a71986e5de7e60152ac46cb6ae1b0dae63b))
* **deps:** update jdx/mise-action action to v5.7.0 ([f9ca8a4](https://github.com/muhlba91/flight-briefing-backend/commit/f9ca8a4e11f1d15ae8ae5015ca593003f71e9dac))
* **deps:** update jdx/mise-action action to v5.7.1 ([4cef581](https://github.com/muhlba91/flight-briefing-backend/commit/4cef5811521f99b73b8d8daa50fbbf2c6c8e5ac0))
* **deps:** update module github.com/jackc/pgx/v5 to v5.14.0 ([f624fd1](https://github.com/muhlba91/flight-briefing-backend/commit/f624fd1babbd8263ea527239e81547b7c2dc8b2a))
* **deps:** update module github.com/jackc/pgx/v5 to v5.14.1 ([3f39b30](https://github.com/muhlba91/flight-briefing-backend/commit/3f39b301628519167d2dbf87a4846ca51f106899))
* **deps:** update module github.com/oapi-codegen/runtime to v1.10.1 ([c46fe42](https://github.com/muhlba91/flight-briefing-backend/commit/c46fe4278d223f3551c53e5d34ff4cae505660a6))
* **deps:** update step-security/harden-runner action to v2.24.1 ([0dc487f](https://github.com/muhlba91/flight-briefing-backend/commit/0dc487febaa30e6171b9c2fa628ac6ca8f690843))
* note sse write timeout ([b172af9](https://github.com/muhlba91/flight-briefing-backend/commit/b172af98b7a2fa63d039add2f65f62f8fd9b66f0))
* **release:** add release-please setup ([a850b80](https://github.com/muhlba91/flight-briefing-backend/commit/a850b805d71f2d76c45b4bf8585b40cff8070053))
* update gitignore template ([3966547](https://github.com/muhlba91/flight-briefing-backend/commit/3966547ca7552ea489185f75a1d4fb3ac0816389))
