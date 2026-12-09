## [1.3.0](https://github.com/TheArqsz/ct-hulhu/compare/v1.2.2...v1.3.0) (2026-12-09)


### Features

* **output:** add -nd to turn off deduplication ([60fe633](https://github.com/TheArqsz/ct-hulhu/commit/60fe63356f1e2a106b80d04fd8a2f77490bdd0da))


### Bug Fixes

* **ctlog:** discard get-entries results past the requested range ([19bb4c4](https://github.com/TheArqsz/ct-hulhu/commit/19bb4c4186c3760d18b864219bf273022d1265c7))
* **runner:** scrape a log named twice only once ([16e44b1](https://github.com/TheArqsz/ct-hulhu/commit/16e44b10a84f43ba69480fecf6f75d43f79dc40f))


### Performance Improvements

* **output:** remember plain-text values as 128-bit hashes ([f6ac36f](https://github.com/TheArqsz/ct-hulhu/commit/f6ac36f3891779d0810caf62ca411f5162ef9d7b))

## [1.2.2](https://github.com/TheArqsz/ct-hulhu/compare/v1.2.1...v1.2.2) (2026-12-09)


### Performance Improvements

* **certparser:** speed up filtering with many domains ([0c5fc38](https://github.com/TheArqsz/ct-hulhu/commit/0c5fc38f91b1704bab0f29b8ab0232bba1da499e))
* **ctlog:** rebuild a tile's leaves in one buffer ([0501b32](https://github.com/TheArqsz/ct-hulhu/commit/0501b3294f41ef53c5723f43035a8c7019ef2f61))
* **ctlog:** size response buffers from Content-Length ([396f7f2](https://github.com/TheArqsz/ct-hulhu/commit/396f7f2adf20a5880a9222fa649c70016b5b7903))
* **ctlog:** stop requesting a log that keeps failing ([8033eec](https://github.com/TheArqsz/ct-hulhu/commit/8033eecdf530c5959e286e716cacec28875f9e76))
* **runner:** scrape up to four logs concurrently ([36be6cc](https://github.com/TheArqsz/ct-hulhu/commit/36be6cc78b37d46defbe11d0ebbcb2c712e7ddc4))

## [1.2.1](https://github.com/TheArqsz/ct-hulhu/compare/v1.2.0...v1.2.1) (2026-12-09)


### Performance Improvements

* **runner:** end monitor steps on a batch boundary ([f49dd69](https://github.com/TheArqsz/ct-hulhu/commit/f49dd692e1def4af03f271dc25c2555d8b9a4d15))

## [1.2.0](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.11...v1.2.0) (2026-12-09)


### Features

* **runner:** follow logs that have saved monitor state ([8527e09](https://github.com/TheArqsz/ct-hulhu/commit/8527e09a8d4b20e336592940b3aa37c075aa9eb3))
* **runner:** resume monitor from its saved position ([cdfa352](https://github.com/TheArqsz/ct-hulhu/commit/cdfa352db64dc5d45951f328508f4bdc44b0ae77))


### Bug Fixes

* **output:** finish a partial line before appending ([d1b429f](https://github.com/TheArqsz/ct-hulhu/commit/d1b429f115bdead56acb4e49004149e61c6b8d93))
* **runner:** fetch large monitor backlogs in steps ([4ce6903](https://github.com/TheArqsz/ct-hulhu/commit/4ce69039438bbb4d8499470006349c19bbb7ab33))
* **runner:** show the full log URL in monitor messages ([fcc88c3](https://github.com/TheArqsz/ct-hulhu/commit/fcc88c31ad8d1f2dd9c2aaa0f13bf9eee5e7b083))
* **runner:** sync resume state before renaming it ([fb1f996](https://github.com/TheArqsz/ct-hulhu/commit/fb1f996a73c76a0cc4d3166d7dd314c1528a2ec9))

## [1.1.11](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.10...v1.1.11) (2026-12-08)


### Bug Fixes

* **parser:** keep IP common names out of domains ([79a068c](https://github.com/TheArqsz/ct-hulhu/commit/79a068cfafe1383347b6a8be1c60c77018d81409))
* **parser:** report the real issuer for precertificates ([bad5152](https://github.com/TheArqsz/ct-hulhu/commit/bad5152ea0e557e334424c112a9cb5849715606d))
* **runner:** disable colour when stderr is not a terminal ([4358f8a](https://github.com/TheArqsz/ct-hulhu/commit/4358f8ad8fcd70f0a9625a387ad9ba1e3f9089bc))
* **runner:** exit non-zero when a scrape is incomplete ([cbee650](https://github.com/TheArqsz/ct-hulhu/commit/cbee65087bf291a078e4d41721e5865b4c603235))
* **runner:** poll each monitored log on its own loop ([c94fa59](https://github.com/TheArqsz/ct-hulhu/commit/c94fa59d3a971f4d38547fb5ae67fe5a696c2a96))

## [1.1.10](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.9...v1.1.10) (2026-12-08)


### Bug Fixes

* **certparser:** list certificate names in a stable order ([6183ce6](https://github.com/TheArqsz/ct-hulhu/commit/6183ce6df7a29963f3a64692910f5b3c211040de))
* **runner:** do not split a character when truncating ([76bbdce](https://github.com/TheArqsz/ct-hulhu/commit/76bbdce3ddef5d78ad6225494874160f240df452))
* **runner:** honour the NO_COLOR environment variable ([45576be](https://github.com/TheArqsz/ct-hulhu/commit/45576be0463c1408806644bd05f1ca9e4027ff2c))

## [1.1.9](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.8...v1.1.9) (2026-12-08)


### Bug Fixes

* **updater:** replace the running binary on Windows ([70ba3bc](https://github.com/TheArqsz/ct-hulhu/commit/70ba3bc1b0de08b076ef6831119ff70c1f3f57db))

## [1.1.8](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.7...v1.1.8) (2026-12-07)


### Bug Fixes

* **output:** count written lines in Stats instead of dedup keys ([8b5fe89](https://github.com/TheArqsz/ct-hulhu/commit/8b5fe89d302f402c3c6c1023ad79e2a899e7c354))
* **output:** strip C1, bidi controls and invalid UTF-8 in Sanitize ([25d87bc](https://github.com/TheArqsz/ct-hulhu/commit/25d87bcd6a8d84cbd9d5f5b81a0a16a7841b838c))
* **runner:** handle SIGTERM and let a second signal force exit ([8e3b824](https://github.com/TheArqsz/ct-hulhu/commit/8e3b8243161216bdb9a04427e0299d733447cbee))

## [1.1.7](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.6...v1.1.7) (2026-12-07)


### Bug Fixes

* **certparser:** convert internationalised domain filters to punycode ([c0f4677](https://github.com/TheArqsz/ct-hulhu/commit/c0f4677af67f63961edac7ca6931d4f7d14833ed))
* **certparser:** match IP address filters against IP SANs ([d173b72](https://github.com/TheArqsz/ct-hulhu/commit/d173b726b4a850938235904acce3cbbea6fdc51a))
* **certparser:** normalise trailing dot, wildcard and empty domain filters ([cc5f7e9](https://github.com/TheArqsz/ct-hulhu/commit/cc5f7e97aa3dedbd23b80ab8f766bdb86693dafc))

## [1.1.6](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.5...v1.1.6) (2026-12-07)


### Bug Fixes

* **ctlog:** return from FetchRange as soon as workers finish ([d5109da](https://github.com/TheArqsz/ct-hulhu/commit/d5109da7ecc5eb99bfc409eb658585901759a126))
* **ctlog:** scale workers on the error rate of each window ([ef751aa](https://github.com/TheArqsz/ct-hulhu/commit/ef751aa3502ca20120de26f9e6883e0dd12819ee))

## [1.1.5](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.4...v1.1.5) (2026-12-07)


### Bug Fixes

* **ctlog:** apply -rl to every request ([b2c7b1d](https://github.com/TheArqsz/ct-hulhu/commit/b2c7b1d7d0a03d97e4b230d3f3132497f712d2fe))
* **ctlog:** do not retry client errors ([f79aece](https://github.com/TheArqsz/ct-hulhu/commit/f79aece90122e600ae87d5abf4f379d4e05c4853))
* **ctlog:** honour Retry-After on 429 and 503 ([0047421](https://github.com/TheArqsz/ct-hulhu/commit/004742128f064c48e32c77bd1c015d86a3ab31d2))

## [1.1.4](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.3...v1.1.4) (2026-12-07)


### Bug Fixes

* **runner:** stop scraping when output cannot be written ([fccae22](https://github.com/TheArqsz/ct-hulhu/commit/fccae224828750f7349e2736bd99c468832a0bcb))

## [1.1.3](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.2...v1.1.3) (2026-12-07)


### Bug Fixes

* **updater:** report failures and never fall back on checksum mismatch ([3acb5e5](https://github.com/TheArqsz/ct-hulhu/commit/3acb5e5f0ad08efd65f7836f62cd962c015eb13f))
* **updater:** select release archive by exact name ([9b08bde](https://github.com/TheArqsz/ct-hulhu/commit/9b08bde0fb4491710f3a806b218172bc3e9c1ee7))

## [1.1.2](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.1...v1.1.2) (2026-12-07)


### Bug Fixes

* **ctlog:** retry failed batches before dropping them ([1be5c9a](https://github.com/TheArqsz/ct-hulhu/commit/1be5c9aff73a11b053c49e23663b01ced30613de))
* **runner:** re-fetch entries monitor failed to get ([735de6b](https://github.com/TheArqsz/ct-hulhu/commit/735de6b51407c22ef0789cd189c17d9564af0769))

## [1.1.1](https://github.com/TheArqsz/ct-hulhu/compare/v1.1.0...v1.1.1) (2026-12-07)


### Bug Fixes

* **runner:** exit with an error when every log fails ([a807413](https://github.com/TheArqsz/ct-hulhu/commit/a8074136089a16f85a47a7262918a47a618fc6c4))

## [1.1.0](https://github.com/TheArqsz/ct-hulhu/compare/v1.0.0...v1.1.0) (2026-12-07)


### Features

* **ctlog:** read static-ct-api logs ([a7652c1](https://github.com/TheArqsz/ct-hulhu/commit/a7652c126d83bddec992c726d6b1f8540e898dff))
* **loglist:** include tiled logs ([51e7354](https://github.com/TheArqsz/ct-hulhu/commit/51e73540708268df382663fec53084f743cee05f))
* **runner:** detect tiled logs given with -lu ([492d959](https://github.com/TheArqsz/ct-hulhu/commit/492d959ccce84146b2a95edde66a9b37c216fa6e))
* **runner:** warn before scraping entire logs ([7b3f8a9](https://github.com/TheArqsz/ct-hulhu/commit/7b3f8a9ac1b5530ffeadc9c057d653996c797115))


### Bug Fixes

* **ctlog:** stop retrying not found responses ([cad19a0](https://github.com/TheArqsz/ct-hulhu/commit/cad19a0bd01e207277c0bdefdcdd8a8f49b94d26))
* **runner:** show full log urls in list output ([479624f](https://github.com/TheArqsz/ct-hulhu/commit/479624f828b9cca19bd03b264472011cf80ef908))


### Performance Improvements

* **ctlog:** align fetch batches to batch size ([63a2385](https://github.com/TheArqsz/ct-hulhu/commit/63a23855a29a002ca356a7a4a411cbcc92bd90e2))

## [1.0.0](https://github.com/TheArqsz/ct-hulhu/compare/v0.1.5...v1.0.0) (2026-12-07)


### ⚠ BREAKING CHANGES

* **runner:** piped input is no longer read implicitly, pass -d - to read domains from stdin.

### Bug Fixes

* **certparser:** ignore common names that are not hostnames ([2b2add6](https://github.com/TheArqsz/ct-hulhu/commit/2b2add6598a61030e978a933766ae06925e48fa4))
* **certparser:** parse precertificates from extra_data ([7762e53](https://github.com/TheArqsz/ct-hulhu/commit/7762e5361062356c89f8618f4019e482580e21bd))
* **ctlog:** do not count cancelled requests as dropped ([d626896](https://github.com/TheArqsz/ct-hulhu/commit/d62689673818406d394c42682dbb34eae67fc863))
* **ctlog:** honor proxy settings ([20b4d1f](https://github.com/TheArqsz/ct-hulhu/commit/20b4d1f97019474b1136e2df448e9f39971eb1c4))
* **output:** append to the output file when resuming ([4b834ae](https://github.com/TheArqsz/ct-hulhu/commit/4b834aea8c64ce517eb43b1bcaf6f6a0f5ae0b30))
* **output:** deduplicate json results by log entry ([1487941](https://github.com/TheArqsz/ct-hulhu/commit/1487941c1051f9d315d20c27f1faa53629045804))
* **output:** print only matching domains when filtering ([0823eb2](https://github.com/TheArqsz/ct-hulhu/commit/0823eb23c982f9c9d58effaa40fb11b407438f00))
* report entries that fail to parse ([b6d5eb1](https://github.com/TheArqsz/ct-hulhu/commit/b6d5eb19c0d0878bd09cc65df8e84aa13c0253cb))
* **runner:** fail on unreadable or empty domain file ([aaa7a0a](https://github.com/TheArqsz/ct-hulhu/commit/aaa7a0a70f56872b236e271e3009dc4c8ffc347a))
* **runner:** read domains from stdin only with -d - ([af94b8a](https://github.com/TheArqsz/ct-hulhu/commit/af94b8a21e29255ac6363ba28b9fda77f1ed1a7e))
* **runner:** reject empty target and log URL values ([b27c651](https://github.com/TheArqsz/ct-hulhu/commit/b27c651569cfaedcc1c6d3a4f3d2a9d384e9a1a3))
* **runner:** save only contiguous resume progress ([5beb798](https://github.com/TheArqsz/ct-hulhu/commit/5beb79813c0a30dda62f16a5c8639c19eebbb3ea))
* **runner:** write resume state atomically ([d614f7d](https://github.com/TheArqsz/ct-hulhu/commit/d614f7dd2ebc5de807193c699f766853da42a7e8))

## [0.1.5](https://github.com/TheArqsz/ct-hulhu/compare/v0.1.4...v0.1.5) (2026-02-24)


### Bug Fixes

* strip v prefix in getVersion() to prevent double-v in update messages ([4f0aa60](https://github.com/TheArqsz/ct-hulhu/commit/4f0aa60ec2add5a560b00cd020e50f3a6dabe2dc))

## [0.1.4](https://github.com/TheArqsz/ct-hulhu/compare/v0.1.3...v0.1.4) (2026-02-24)


### Bug Fixes

* strip v prefix in getVersion() to prevent double-v in update messages ([d59d24e](https://github.com/TheArqsz/ct-hulhu/commit/d59d24ea1848d1073129e32611b4d5dc20627b25))

## [0.1.3](https://github.com/TheArqsz/ct-hulhu/compare/v0.1.2...v0.1.3) (2026-02-23)


### Bug Fixes

* Fixed new version wrongly showing up ([8fd704b](https://github.com/TheArqsz/ct-hulhu/commit/8fd704b89f479e06cebd759f76e8e07bc7a5bef1))

## [0.1.2](https://github.com/TheArqsz/ct-hulhu/compare/v0.1.1...v0.1.2) (2026-02-23)


### Bug Fixes

* Add upper bounds for workers, parse-workers, batch-size, and retries ([e5f30a7](https://github.com/TheArqsz/ct-hulhu/commit/e5f30a7839a534fb9ba8a2b07e47c543d2be4f4e))
* Bound deduplication map at 1M entries ([0d4e870](https://github.com/TheArqsz/ct-hulhu/commit/0d4e870e0702c9737d52516ed921c78dc230b282))
* Cap retry backoff at 30 seconds ([9c4f252](https://github.com/TheArqsz/ct-hulhu/commit/9c4f2527f5cc033cd76e7d2ae38aaf922888d5ee))
* Enforce TLS 1.2 minimum on CT log HTTP client ([fff765f](https://github.com/TheArqsz/ct-hulhu/commit/fff765fc82da816343f4fcbdc1d21ccf08a354a9))
* Sanitize operator/description in JSON list-logs output ([c059974](https://github.com/TheArqsz/ct-hulhu/commit/c059974c68541bd357631e15cd5edd6292b37153))

## [0.1.1](https://github.com/TheArqsz/ct-hulhu/compare/v0.1.0...v0.1.1) (2026-02-22)


### Bug Fixes

* simplified parts of code, removed redundant code and version getter ([df36564](https://github.com/TheArqsz/ct-hulhu/commit/df36564c42835ba417414189e4121e422e8ac8ac))

## [0.1.0](https://github.com/TheArqsz/ct-hulhu/compare/bacf76f9722141a88cd00a054b6b0281a4500c05...v0.1.0) (2026-02-22)


### Features

* First commit ([bacf76f](https://github.com/TheArqsz/ct-hulhu/commit/bacf76f9722141a88cd00a054b6b0281a4500c05))

