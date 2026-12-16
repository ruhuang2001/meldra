# Changelog

All notable changes to Meldra are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). This file is updated automatically
by Release Please from Conventional Commits.

## [0.7.1](https://github.com/ruhuang2001/meldra/compare/v0.7.0...v0.7.1) (2026-12-16)


### Bug Fixes

* **agent:** bound historical tool output on provider replay ([8f2a214](https://github.com/ruhuang2001/meldra/commit/8f2a21436b83c1e837fb9109414d07bad28651b8))
* **ci:** preserve clean checkout timestamps in swe-gym workers ([a46789e](https://github.com/ruhuang2001/meldra/commit/a46789ecb6cb5ff2cd2703052683cab009e446b9))
* **ci:** reject truncated fixed-length rsi responses ([0dd2cb2](https://github.com/ruhuang2001/meldra/commit/0dd2cb20af5daaff70845baceb47dbfcf07d5066))
* **ci:** retain per-attempt swe-gym timeout evidence ([66a156d](https://github.com/ruhuang2001/meldra/commit/66a156d94daffd5d152e8f95c5c7f8092334c3e0))
* **ci:** separate swe-gym container creation from startup ([accf1d3](https://github.com/ruhuang2001/meldra/commit/accf1d3504b2f2785b37a22b647e8882a4446038))
* **ci:** treat discovery issue mentions as literal text ([84c9814](https://github.com/ruhuang2001/meldra/commit/84c98145b5ebe1f047993141cdabf72509781aae))
* **runtime:** preserve reviewed changes and recovery evidence ([d7df9f6](https://github.com/ruhuang2001/meldra/commit/d7df9f62895a2f3617c1d4eeb57407fd53a1b976))


### Performance

* **workspace:** speed up workspace tools and verify CLI behavior in CI ([a280fb3](https://github.com/ruhuang2001/meldra/commit/a280fb308c82b6751a951827676e2fd9266bcf29))

## [0.7.0](https://github.com/ruhuang2001/meldra/compare/v0.6.1...v0.7.0) (2026-12-03)


### Features

* **agent:** add local lifecycle command hooks ([#98](https://github.com/ruhuang2001/meldra/issues/98)) ([ff2b9c8](https://github.com/ruhuang2001/meldra/commit/ff2b9c899c399447253bd9a7f94143cce68ec215))
* **agent:** support agent plugins v1.0.0 packages ([#97](https://github.com/ruhuang2001/meldra/issues/97)) ([6b0c381](https://github.com/ruhuang2001/meldra/commit/6b0c38145929e34c81f6b6aefd48096aaf80c48a))
* **ci:** add maintainer rsi campaigns with swe-gym discovery ([9b88d1e](https://github.com/ruhuang2001/meldra/commit/9b88d1e552d979115e5fe1cc45398980b03c01c2))
* **cli:** add local request observability ([077cd48](https://github.com/ruhuang2001/meldra/commit/077cd484d61e1eb2924a1a782ea6b5fb39135cd3))
* **stream:** add chat completions provider support ([ccf76f9](https://github.com/ruhuang2001/meldra/commit/ccf76f96fe31d66611109285bd0e1c3e18770ec8))
* **stream:** select the provider protocol automatically ([7496219](https://github.com/ruhuang2001/meldra/commit/74962194629fed809882e3734e8f36d78ac3eae0))


### Bug Fixes

* **agent:** check hook context in comparisons and distinguish search warnings ([84d45f6](https://github.com/ruhuang2001/meldra/commit/84d45f6e7f5f40c621334a17988bc117b25cd07b))
* **agent:** keep prompt rejection reasons private and restore input ([4228e69](https://github.com/ruhuang2001/meldra/commit/4228e69ad995fbc59e04f15e8ebcaf1018325047))
* **agent:** validate busy input and model outcomes before recording ([34bc9fd](https://github.com/ruhuang2001/meldra/commit/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55))
* **ci:** harden rsi swe-gym grading and provider relay ([45688fb](https://github.com/ruhuang2001/meldra/commit/45688fb2f627448ec1291d106e7c1b504c4abf4c))
* **ci:** reject crashed swe-gym test runs and runner exit codes ([de828c1](https://github.com/ruhuang2001/meldra/commit/de828c1b0a83d04d90cb9600e706acb83ea868f7))
* **workspace:** report search truncation accurately and align update tests ([8650e6e](https://github.com/ruhuang2001/meldra/commit/8650e6eba71dc951379bda9c03f58f482e765827))

## [0.6.1](https://github.com/ruhuang2001/meldra/compare/v0.6.0...v0.6.1) (2026-11-25)


### Bug Fixes

* **cli:** resolve updates without the GitHub API ([d814d66](https://github.com/ruhuang2001/meldra/commit/d814d6658a96e7f457e6278a30133beb5f5febf6))

## [0.6.0](https://github.com/ruhuang2001/meldra/compare/v0.5.0...v0.6.0) (2026-11-25)


### Features

* **agent:** add approved git checkpoints and session controls ([24169a9](https://github.com/ruhuang2001/meldra/commit/24169a9a4f90112268afbbe74bbad3218d1c342d))
* **agent:** support inline mcp images and browser interaction ([5045f29](https://github.com/ruhuang2001/meldra/commit/5045f29ecf56a22e2215ef3cf0aa820179052b43))
* **config:** add a token-based compaction trigger ([c45c947](https://github.com/ruhuang2001/meldra/commit/c45c947e1aeef583d915cd2826199a19aa23d2e9))
* **tui:** add composer mode badge and shift-tab switching ([beb7c44](https://github.com/ruhuang2001/meldra/commit/beb7c44485600648a3d8a4d42d9ea1111c4043ca))
* **tui:** enable mouse wheel scrolling in the timeline ([864fd9a](https://github.com/ruhuang2001/meldra/commit/864fd9a1486cc64fe2cff1505e3cbbcd6d5860b6))
* **tui:** fold consecutive exploration calls into one line ([e6c4e7b](https://github.com/ruhuang2001/meldra/commit/e6c4e7b2a3071c4cfa4ae9fa312cd4ab3f237ff9))
* **tui:** show token usage and context waterline in the footer ([e8c62b3](https://github.com/ruhuang2001/meldra/commit/e8c62b3b74c0737781540241fcfe0c49328baeec))
* **workspace:** keep a bounded undo stack instead of one step ([82f915f](https://github.com/ruhuang2001/meldra/commit/82f915f96f877e8a0adefdc92f71dd275ae81957))
* **workspace:** summarize git_review with stats before diffs ([39dd095](https://github.com/ruhuang2001/meldra/commit/39dd09569b450cca0870280fa14d617700dbf0a7))
* **workspace:** support renames in apply_patch ([7836469](https://github.com/ruhuang2001/meldra/commit/7836469dd030201ef09cd34d587d1b41bac6724d))


### Bug Fixes

* **agent:** address mcp validation and verification review findings ([1bf2e9c](https://github.com/ruhuang2001/meldra/commit/1bf2e9c19246072635752ce5c3765d5b19afcb59))
* **agent:** close review safety and verification gaps ([1a32bd4](https://github.com/ruhuang2001/meldra/commit/1a32bd487b99fd1c511d949385053a87521022ed))
* **agent:** validate numeric elicitation answers against the original schema ([4522d5b](https://github.com/ruhuang2001/meldra/commit/4522d5bc72f3cddecd305a2e83f3d3c808461cc4)), closes [#86](https://github.com/ruhuang2001/meldra/issues/86)
* **ci:** run local checks across python minor versions ([2aa62b4](https://github.com/ruhuang2001/meldra/commit/2aa62b4d80b867effc1211b1a2859898858f7c4d))
* **tui:** execute asynchronous mode commands in tests ([c67307f](https://github.com/ruhuang2001/meldra/commit/c67307f3804db0b03972d3bd6dc814c8fce0be2f))
* **tui:** stop printing a mode notice above the composer badge ([9ffdaae](https://github.com/ruhuang2001/meldra/commit/9ffdaae2c3893cd6a6715a28c75ada95892ec5bc))
* **tui:** track pending mode changes and ignore repeated shift-tab ([3d5778f](https://github.com/ruhuang2001/meldra/commit/3d5778ff15ba4bd09a538f93175a02951ecfafcb))


### Performance

* **ci:** accelerate actions without dropping checks ([#77](https://github.com/ruhuang2001/meldra/issues/77)) ([470c24a](https://github.com/ruhuang2001/meldra/commit/470c24a917edb8a7caf1ec9135016ee64e68a7e4))

## [0.5.0](https://github.com/ruhuang2001/meldra/compare/v0.4.2...v0.5.0) (2026-11-02)


### Features

* **agent:** add audited web fetch and search backends ([7a059c3](https://github.com/ruhuang2001/meldra/commit/7a059c3161a97bfa277a30e48b9510c6ddf51260))
* **agent:** add model-generated context compaction ([fb9cc0c](https://github.com/ruhuang2001/meldra/commit/fb9cc0cb0a7ff5c11fd36af7a5dd2ac9b1b12bd2))
* **agent:** add regex search and stable session titles ([c8a05e3](https://github.com/ruhuang2001/meldra/commit/c8a05e3dbbcb3f10e8202c31853d4b88abc7a167))
* **agent:** add resumable benchmark tooling and image inputs ([8eb7bd6](https://github.com/ruhuang2001/meldra/commit/8eb7bd6cd6e137365abfe61880fc72dbbc323e68))
* **agent:** attach immutable image file references ([fe189b7](https://github.com/ruhuang2001/meldra/commit/fe189b7d1b9f496160df5b4ee9456ce753851c41))
* **cli:** add custom slash commands and completion ([115238b](https://github.com/ruhuang2001/meldra/commit/115238b7c2cda176c32debee710355c0cd05425e))
* **stream:** add json event output and exact approval resume ([940f929](https://github.com/ruhuang2001/meldra/commit/940f9299c51196efd8bd9e6f476d3aa10bfb1080))


### Bug Fixes

* **agent:** declare retained image snapshots once ([f926938](https://github.com/ruhuang2001/meldra/commit/f926938531e18ef882d31c543c9231976b412b51))
* **agent:** inject compacted summaries once ([9f80c9f](https://github.com/ruhuang2001/meldra/commit/9f80c9f8b4b5187395952ab1ed0df81a366f4951))
* **agent:** preserve compaction recovery identities and errors ([06475fe](https://github.com/ruhuang2001/meldra/commit/06475fe4c45d67638e5448ea0648ec244de72334))
* **agent:** preserve retained compaction evidence ([3a4569c](https://github.com/ruhuang2001/meldra/commit/3a4569c41c4c59c4436112ff820fad9db246b630))
* **agent:** preserve web approval and hidden content boundaries ([d4b18c0](https://github.com/ruhuang2001/meldra/commit/d4b18c03534c17ee0d3bae12d3d1bbab2426c94a))
* **ci:** normalize overlay fixture build paths ([a830164](https://github.com/ruhuang2001/meldra/commit/a830164f150f96839e0f12d86615f301295c271c))
* **ci:** verify native integration fixture activation ([d1dd5ae](https://github.com/ruhuang2001/meldra/commit/d1dd5aeecb3eae65c6965dc8f89d08f05096eb1f))
* **stream:** bind approval replay to durable undo and mcp identity ([3fc7a4c](https://github.com/ruhuang2001/meldra/commit/3fc7a4cd1da1be762bae00c4871fc2544335980a))
* **stream:** resolve mcp approval executables in workspace ([445f811](https://github.com/ruhuang2001/meldra/commit/445f811233e7c5e6f1753496afb45b9dcae6d0f1))


### Performance

* **workspace:** reduce file search allocations ([9e82501](https://github.com/ruhuang2001/meldra/commit/9e82501e9a1c5d3dabea2ece362ea737405154a5))

## [0.4.2](https://github.com/ruhuang2001/meldra/compare/v0.4.1...v0.4.2) (2026-10-23)


### Bug Fixes

* **cli:** show self-update progress ([489d7b2](https://github.com/ruhuang2001/meldra/commit/489d7b29b97f26f726c190e1106629978bab466d))

## [0.4.1](https://github.com/ruhuang2001/meldra/compare/v0.4.0...v0.4.1) (2026-10-23)


### Bug Fixes

* **cli:** restore clean exits and quiet repeated skill notices ([22cd580](https://github.com/ruhuang2001/meldra/commit/22cd580430fda7b5f97b3fe38b5140374d799060))
* **release:** preserve historical tag validation ([#58](https://github.com/ruhuang2001/meldra/issues/58)) ([2609262](https://github.com/ruhuang2001/meldra/commit/260926285c06087ef283653936feed755f0bd9f6))
* **release:** remove test bytecode before publishing ([#53](https://github.com/ruhuang2001/meldra/issues/53)) ([581c38a](https://github.com/ruhuang2001/meldra/commit/581c38a4b8f13c4d2c8e92c8ccfb82e486675b25))
* **release:** run full checks on native arm64 ([#56](https://github.com/ruhuang2001/meldra/issues/56)) ([9970b1f](https://github.com/ruhuang2001/meldra/commit/9970b1fbce9e80a541bbd996e2927ffff385898f))
* **release:** separate race and coverage validation ([#57](https://github.com/ruhuang2001/meldra/issues/57)) ([1015a9d](https://github.com/ruhuang2001/meldra/commit/1015a9dc24179f60f0c1fd9acbf62668ca799440))
* **release:** serialize instrumented package checks ([#55](https://github.com/ruhuang2001/meldra/issues/55)) ([d455a52](https://github.com/ruhuang2001/meldra/commit/d455a52d9501e8bdff66a0301f6c6c0ccf469e76))
* **tui:** describe editing and read-only modes plainly ([9fc1fff](https://github.com/ruhuang2001/meldra/commit/9fc1fff491755f5fb1f2558bba9b205753c1b265))
* **tui:** simplify session header and label runtime policy ([43ac3b9](https://github.com/ruhuang2001/meldra/commit/43ac3b9f1a0a0f2ee03712c74898b40e99e1481f))

## [0.4.0](https://github.com/ruhuang2001/meldra/compare/v0.3.0...v0.4.0) (2026-10-22)


### Features

* **agent:** add project context and foreground task controls ([901b6b4](https://github.com/ruhuang2001/meldra/commit/901b6b443fb41732928cb65b5163f53d75fcd626))
* **cli:** add self-update command and cached release check ([09bed45](https://github.com/ruhuang2001/meldra/commit/09bed450c098ccd8ae77b6c1dbaed1e531ab4be4))
* **session:** persist managed processes and run policies ([46c8cd3](https://github.com/ruhuang2001/meldra/commit/46c8cd3d018c4345e147f55b3eb2dd7465b403cd))


### Bug Fixes

* **agent:** correct skills cache protection expectations ([14acaa5](https://github.com/ruhuang2001/meldra/commit/14acaa5526ad09f55ff0ff5be8a8092870d7f095))
* **agent:** harden review boundaries and live output ([b3ad56f](https://github.com/ruhuang2001/meldra/commit/b3ad56ffad2d267225751e7cffedfca835ed2354))
* **agent:** preserve runtime boundaries after review ([1a35ac4](https://github.com/ruhuang2001/meldra/commit/1a35ac46efaeb13bed31e7909625e28a8e831c42))
* **agent:** retain normal cancellation and isolate test coverage ([d41e040](https://github.com/ruhuang2001/meldra/commit/d41e040e4c1879c39d80b3c7065cf31d1acadb26))
* **ci:** update Go toolchain for security fix ([23d9abf](https://github.com/ruhuang2001/meldra/commit/23d9abf3570cff5c00376c8228ab3d2dbff6edf2))
* **release:** keep legacy tag checks outside the checkout ([d633788](https://github.com/ruhuang2001/meldra/commit/d63378887c133fad5a37d76751ea483f50019060))
* **release:** separate check evidence from release artifacts ([e8f841a](https://github.com/ruhuang2001/meldra/commit/e8f841a6e8821805605876e906689e30ace07434))
* **release:** verify security toolchain in release binaries ([fb55174](https://github.com/ruhuang2001/meldra/commit/fb55174249e00d1ff0db90ed0527e10a1f334cd9))

## [0.3.0](https://github.com/ruhuang2001/meldra/compare/v0.2.0...v0.3.0) (2026-10-10)


### Features

* **agent:** add bounded skills discovery and loading ([91a71e4](https://github.com/ruhuang2001/meldra/commit/91a71e4c30fbef7f076c0eb7f6d9c5af141ece33))
* **agent:** add MCP client and server workflows ([0d2a825](https://github.com/ruhuang2001/meldra/commit/0d2a8259d7870625f534ed6134f473da3cd8eecf))


### Bug Fixes

* **agent:** address skills and runtime review findings ([ac350bb](https://github.com/ruhuang2001/meldra/commit/ac350bbc24e3c62efd91b3d553366547eda6d48e))
* **agent:** close remaining MCP validation and dispatch gaps ([81eefa6](https://github.com/ruhuang2001/meldra/commit/81eefa6da5ca8de970e54330f3bf2fa048940f8e))
* **agent:** enforce MCP numeric and credential limits ([eaa77de](https://github.com/ruhuang2001/meldra/commit/eaa77de90dc30e866970234b02ae7a190b6d8419))
* **agent:** finish OAuth callback responses before shutdown ([2f13483](https://github.com/ruhuang2001/meldra/commit/2f134836622a7a7fc179121395d702280d7f4a43))
* **agent:** harden MCP authorization and runtime boundaries ([ec3d58d](https://github.com/ruhuang2001/meldra/commit/ec3d58da0dbee58a39fec42c0c58eb3205a46827))
* **agent:** harden MCP review boundaries and record verification ([18f1794](https://github.com/ruhuang2001/meldra/commit/18f1794f67924b14923b1db48a34d6cbe033463f))
* **cli:** preserve unpollable stdin on Linux ([fbc96d1](https://github.com/ruhuang2001/meldra/commit/fbc96d1735dbc0bba92dc206f05647d5a47a3c56))
* **session:** preserve legacy provider replay identities ([e89f90b](https://github.com/ruhuang2001/meldra/commit/e89f90b246d09c8e1fd21d1fac6c4c0e87a96b3d))
* **stream:** adapt tool output and events to updated SDK ([b097886](https://github.com/ruhuang2001/meldra/commit/b097886d9778234c41ad6ed03a472ef770687de6))
* **stream:** preserve recovered assistant output positions ([a12b1f3](https://github.com/ruhuang2001/meldra/commit/a12b1f30b191a6f733eefde387163412b47c8737))

## [0.2.0](https://github.com/ruhuang2001/meldra/compare/v0.1.0...v0.2.0) (2026-10-09)


### Features

* **agent:** integrate foreground recovery and task controls ([c2fbb33](https://github.com/ruhuang2001/meldra/commit/c2fbb33216c1c3394e483601667efd69dc77c430))
* **session:** persist task records and execution ownership ([0bb40ea](https://github.com/ruhuang2001/meldra/commit/0bb40ea6a3b3284200fcdfc276058d563bdc4e3a))


### Bug Fixes

* **agent:** harden execution recovery and provider replay ([f8ab8ae](https://github.com/ruhuang2001/meldra/commit/f8ab8aef2d5109790e4ba69f403dc08566f2b509))
* **agent:** preserve recovery evidence across failure boundaries ([0c40e43](https://github.com/ruhuang2001/meldra/commit/0c40e4388f92cceff2fca46ddad54c9397fb0ff4))
* **agent:** resolve remaining runtime and recovery issues ([4be7c2e](https://github.com/ruhuang2001/meldra/commit/4be7c2e3efb6a842ade7b0a91837789209816639))
* **ci:** update Go toolchain for security fixes ([9d28c09](https://github.com/ruhuang2001/meldra/commit/9d28c0910b81e857ca2270987c8750debafc7daf))
* **cli:** remove custom provider startup warning ([8dd71d2](https://github.com/ruhuang2001/meldra/commit/8dd71d2044162a3b65c3c7dd183d8034d2a4d62c))
* **session:** stop execution after snapshot persistence failures ([7fcd435](https://github.com/ruhuang2001/meldra/commit/7fcd435648ad5416605e74fcf7ce6062d9c7a4bb))
* **stream:** preserve terminal tool identity during merge ([744547f](https://github.com/ruhuang2001/meldra/commit/744547f7f145a29a5f2a59a4552d2991f3a95120))
* **tui:** simplify session identification at startup ([35b9507](https://github.com/ruhuang2001/meldra/commit/35b95074390b29509c83f8f45a6075dee701a12a))


### Performance

* **stream:** assemble completed text only when needed ([170fe97](https://github.com/ruhuang2001/meldra/commit/170fe979db83ff81bb9bcf6914c60cbb19436d70))

## [0.1.0](https://github.com/ruhuang2001/meldra/compare/v0.1.0-alpha.4...v0.1.0) (2026-09-15)


### Features

* **agent:** remove turn execution limits ([5b511d8](https://github.com/ruhuang2001/meldra/commit/5b511d8f326e2e301b8b8cc9ee2475898d893cd9))


### Bug Fixes

* **tui:** preserve native copy and valid file output ([fbc5d9f](https://github.com/ruhuang2001/meldra/commit/fbc5d9fa5eecb7e94285c65df1dcf6a7c8ec3c23))

## [0.1.0-alpha.4](https://github.com/ruhuang2001/meldra/compare/v0.1.0-alpha.3...v0.1.0-alpha.4) (2026-08-28)


### Features

* **agent:** improve runtime safety and efficiency ([f78cd18](https://github.com/ruhuang2001/meldra/commit/f78cd18bb8dbe62bcdf8df5dc99148b8f43d1931))
* **agent:** improve verification and runtime safeguards ([141bd6f](https://github.com/ruhuang2001/meldra/commit/141bd6f0c9b3895d3d75d5c46de14f8de812bb3f))
* **benchmarks:** record sanityharness baselines ([428d6d8](https://github.com/ruhuang2001/meldra/commit/428d6d89c7aaa29e9a2de39dd5cc0edec0881fe0))
* **ci:** acknowledge package requests with a reaction ([ce95bc3](https://github.com/ruhuang2001/meldra/commit/ce95bc3d214c5d5044f18bb8825df58157774917))
* **ci:** add PR comment packaging workflow ([e963c58](https://github.com/ruhuang2001/meldra/commit/e963c58ecf0a3bde710c72192c324188fb1a4574))
* **session:** improve resume and TUI experience ([7d4fc9d](https://github.com/ruhuang2001/meldra/commit/7d4fc9d05c332f36657f16715ef7c85cc0cfc2ff))


### Bug Fixes

* **agent:** limit provider responses ([aa78c7b](https://github.com/ruhuang2001/meldra/commit/aa78c7b10fce1655eb3fee9d4bf56faaf186404a))
* **ci:** grant PR comment notification permissions ([e329277](https://github.com/ruhuang2001/meldra/commit/e3292779e006c5492e830d5a7463b63d1fcd7180))
* **ci:** identify PR package runs by marker ([2d4d67b](https://github.com/ruhuang2001/meldra/commit/2d4d67ba76e046c479372c18eb53847a4aa643b1))
* **ci:** keep PR package comments in report job ([8e12e44](https://github.com/ruhuang2001/meldra/commit/8e12e44e9a7093481f61cf8d0f368cd177d3f790))
* **ci:** keep PR packaging running without comment permissions ([9876d26](https://github.com/ruhuang2001/meldra/commit/9876d26f3244d879aed946906c135e0421adec82))
* **ci:** preserve PR package notifications ([fea2ce8](https://github.com/ruhuang2001/meldra/commit/fea2ce87d3277657690e7285462652fe780b3675))
* **ci:** report PR package status reliably ([664f2ce](https://github.com/ruhuang2001/meldra/commit/664f2ce7f3cf63dce6c3c96cb84d8afb52fb082c))
* **ci:** streamline PR package comments ([253690d](https://github.com/ruhuang2001/meldra/commit/253690d6da1ee94b4ba030027261efa64e55cb91))
* **cli:** resume explicit sessions from saved workspace ([bbba07c](https://github.com/ruhuang2001/meldra/commit/bbba07c8b06094f4282499b23f4809b4d7202319))
* **session:** preserve saved sessions durably ([7cdfe60](https://github.com/ruhuang2001/meldra/commit/7cdfe6010107abb4fdcd1dafd218963522706d99))
* **workspace:** block pytest argument and path expansion ([94bde93](https://github.com/ruhuang2001/meldra/commit/94bde93fada6a2b1768f426ab6d00d06cce4397f))
* **workspace:** bound edits and isolate commands ([e7906eb](https://github.com/ruhuang2001/meldra/commit/e7906eb4703eca38c81e4b9ccfe855f8642544ff))
* **workspace:** restore created directories during rollback ([5424a53](https://github.com/ruhuang2001/meldra/commit/5424a5337a9eca53a7bb48c377218c8d2bbdf554))

## [0.1.0-alpha.3](https://github.com/ruhuang2001/meldra/compare/v0.1.0-alpha.2...v0.1.0-alpha.3) (2026-08-03)


### Features

* **benchmarks:** add sanityharness and swe-bench lite evaluation harnesses ([c8bdafd](https://github.com/ruhuang2001/meldra/commit/c8bdafdbb3f0ef080ed24f486bb96ec81327370c))
* **cli:** add --prompt option for non-interactive agent invocation ([16876e6](https://github.com/ruhuang2001/meldra/commit/16876e6abb86c39882a8ed1418f2792a135e5735))
* **workspace:** allow python3 -m pytest for benchmark self-verification ([30a2c11](https://github.com/ruhuang2001/meldra/commit/30a2c11f5165c111d38ad14baefb85e481077acc))


### Bug Fixes

* **agent:** harden benchmark execution ([95e0946](https://github.com/ruhuang2001/meldra/commit/95e0946941d0d61f209eaf4a67721723212e204e))
* **ci:** upgrade release checks to go 1.26 ([9d79795](https://github.com/ruhuang2001/meldra/commit/9d7979561be33c0267a71990bb70eb52cd52584b))
* **ci:** use goreleaser v2.13.3 for go 1.25.12 compatibility ([f22237f](https://github.com/ruhuang2001/meldra/commit/f22237fc952ab6a9afdd6b2b459ccefa53934e90))
* **release:** harden artifact recovery ([6098681](https://github.com/ruhuang2001/meldra/commit/60986816675e680e71107a76a0ecd8cc750cd87e))
* **release:** make validation and artifact publishing repeatable ([7cd4bf7](https://github.com/ruhuang2001/meldra/commit/7cd4bf7b7a6c4a80771e21c4563e1f2def6821a9))

## [0.1.0-alpha.2](https://github.com/ruhuang2001/meldra/compare/v0.1.0-alpha.1...v0.1.0-alpha.2) (2026-08-02)


### Features

* **tui:** add streaming agent interface ([cfb2779](https://github.com/ruhuang2001/meldra/commit/cfb27799ee76e09b0ab3bd4fdddaf5606a12373f))


### Bug Fixes

* **agent:** preserve custom gateway tool context ([dcaa0cf](https://github.com/ruhuang2001/meldra/commit/dcaa0cfd2a77daf4935d8896825157045682699c))
* **tui:** harden interactive fallback behavior ([d4a01f1](https://github.com/ruhuang2001/meldra/commit/d4a01f1b1bc4cab0ba369ed44efb9dcf1e18adf0))
* **tui:** preserve unicode summaries ([b2e556f](https://github.com/ruhuang2001/meldra/commit/b2e556f07ab4aac7c49cbd1c39136aba07636feb))
* **tui:** surface streaming response state ([971ad95](https://github.com/ruhuang2001/meldra/commit/971ad95c69ec8b1646be5330d79a8608275884e5))

## 0.1.0-alpha.1 (2026-08-01)


### Features

* **agent:** add OpenAI file-editing tool loop ([7b49a4f](https://github.com/ruhuang2001/meldra/commit/7b49a4f9b4ae482ebcc0de025ea0956021d095d4))
* **agent:** add safe workspace workflow ([5fea352](https://github.com/ruhuang2001/meldra/commit/5fea352e9dce5113a56c7bed0973bad81791bd35))


### Bug Fixes

* **agent:** support custom OpenAI-compatible base URLs ([2c13af3](https://github.com/ruhuang2001/meldra/commit/2c13af373892fbfe3d57f0a0cad8d44a7cb06192))
