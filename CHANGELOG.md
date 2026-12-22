# Changelog

## [1.49.0](https://github.com/godwit-email/godwit/compare/v1.48.0...v1.49.0) (2026-12-22)


### Features

* show what takes a mailbox's space, and let AI delete mail through a hold (ADR 0071) ([#1200](https://github.com/godwit-email/godwit/issues/1200)) ([@baranwang](https://github.com/baranwang)) ([c195a47](https://github.com/godwit-email/godwit/commit/c195a47118b590f76489183a544968a44cf733d6))


### Bug Fixes

* **core:** show inline images sent as application/octet-stream ([#1195](https://github.com/godwit-email/godwit/issues/1195)) ([@baranwang](https://github.com/baranwang)) ([4b4184f](https://github.com/godwit-email/godwit/commit/4b4184fb9dd8c3a805a446956952334cb37b3d63)), refs [#1194](https://github.com/godwit-email/godwit/issues/1194)
* **storage:** keep the page following an analysis until it is done ([#1201](https://github.com/godwit-email/godwit/issues/1201)) ([@baranwang](https://github.com/baranwang)) ([a7a0c3d](https://github.com/godwit-email/godwit/commit/a7a0c3d1d06d0d04fb6f00b6066dbf912a08cc18))

## [1.48.0](https://github.com/godwit-email/godwit/compare/v1.47.0...v1.48.0) (2026-12-20)


### Features

* **accounts:** attach an account to another ([#969](https://github.com/godwit-email/godwit/issues/969)) ([@franklintra](https://github.com/franklintra)) ([90287c9](https://github.com/godwit-email/godwit/commit/90287c9c8232f63fd8897e934381bc2455035c63))
* **api:** open drafts and messages from programs and links ([#959](https://github.com/godwit-email/godwit/issues/959)) ([@franklintra](https://github.com/franklintra)) ([996ac07](https://github.com/godwit-email/godwit/commit/996ac0742eb4d4a714098a92d23fc1910a3b4210))
* **app:** show total, unread, and selected message counts in mail header ([#1181](https://github.com/godwit-email/godwit/issues/1181)) ([@seanodonnell](https://github.com/seanodonnell)) ([54450e2](https://github.com/godwit-email/godwit/commit/54450e26458d6bb92e2fc618fffb8813c04705ea))
* **auth:** add Microsoft 365 work and school sign-in over Graph ([#1142](https://github.com/godwit-email/godwit/issues/1142)) ([@micw](https://github.com/micw)) ([e983848](https://github.com/godwit-email/godwit/commit/e983848d8dd2227b0245702d0442b47da1df2069))
* **compose:** plain-text drafts sent as format=flowed ([#964](https://github.com/godwit-email/godwit/issues/964)) ([@franklintra](https://github.com/franklintra)) ([7212d67](https://github.com/godwit-email/godwit/commit/7212d675a959265c9e5d8404c347fd9e69a04c24))
* **compose:** preserve editable tables from HTML and tab-separated clipboard data ([#1166](https://github.com/godwit-email/godwit/issues/1166)) ([@micw](https://github.com/micw)) ([301b355](https://github.com/godwit-email/godwit/commit/301b3554511ead1299b8f077401ccbb4ed149da9))
* **drafts:** keep drafts on the server, per account ([#975](https://github.com/godwit-email/godwit/issues/975)) ([@franklintra](https://github.com/franklintra)) ([da2695b](https://github.com/godwit-email/godwit/commit/da2695ba8dbdc10af26ef92a65bee5523c228872))
* **openpgp:** sign, encrypt, verify and decrypt through the user's GnuPG ([#971](https://github.com/godwit-email/godwit/issues/971)) ([@franklintra](https://github.com/franklintra)) ([5f16cc2](https://github.com/godwit-email/godwit/commit/5f16cc2a3049b97a62a7eeae1c2ed162fdc5bedb))
* **settings:** add network privacy switches for background connections ([#960](https://github.com/godwit-email/godwit/issues/960)) ([@franklintra](https://github.com/franklintra)) ([7c333ea](https://github.com/godwit-email/godwit/commit/7c333ea555a998e64fdbcea0071a55fb1caae2a9))
* **sync:** show per-account folder and download progress ([#1152](https://github.com/godwit-email/godwit/issues/1152)) ([@micw](https://github.com/micw)) ([da7f781](https://github.com/godwit-email/godwit/commit/da7f78158dd8db5e0a686761586524dd6860a6af))
* **theme:** choose the dark palette: Midnight, Dim, Graphite or Slate ([#1075](https://github.com/godwit-email/godwit/issues/1075)) ([@ragokan](https://github.com/ragokan)) ([3ad163e](https://github.com/godwit-email/godwit/commit/3ad163eba660538aab4cc61e14c2ae99b8ea927a))
* **wit:** allow attaching existing email attachments to draft proposals ([#1162](https://github.com/godwit-email/godwit/issues/1162)) ([@seanodonnell](https://github.com/seanodonnell)) ([686bd41](https://github.com/godwit-email/godwit/commit/686bd412bfccf3ef70b848c9a7f460daa33303d7))


### Bug Fixes

* **app:** keep settings sidebar scroll at bottom and stabilize flaky tests ([#1188](https://github.com/godwit-email/godwit/issues/1188)) ([@baranwang](https://github.com/baranwang)) ([1b37ab3](https://github.com/godwit-email/godwit/commit/1b37ab3e693981a88219305a0512ce14945d5f74))
* **app:** keep the empty drafts and contacts messages whole after a refresh ([#1163](https://github.com/godwit-email/godwit/issues/1163)) ([@yxzlwz](https://github.com/yxzlwz)) ([263ee8f](https://github.com/godwit-email/godwit/commit/263ee8f2ff2408c5629b81b51deb3a9caab030b7)), refs [#1160](https://github.com/godwit-email/godwit/issues/1160)
* **app:** preserve navigation clicks across background refreshes ([#1151](https://github.com/godwit-email/godwit/issues/1151)) ([@micw](https://github.com/micw)) ([5e600bf](https://github.com/godwit-email/godwit/commit/5e600bf219a0e91661292991be57c351a3e872a9))
* **app:** skip UI bump on dropped reader prefetch and stabilize test ([#1184](https://github.com/godwit-email/godwit/issues/1184)) ([@baranwang](https://github.com/baranwang)) ([c065a59](https://github.com/godwit-email/godwit/commit/c065a59427324b13cd474eadba22d211c798af37))
* **conn:** classify EOF and connection reset as connect failures ([#1170](https://github.com/godwit-email/godwit/issues/1170)) ([@baranwang](https://github.com/baranwang)) ([483fc87](https://github.com/godwit-email/godwit/commit/483fc876965adbd6b7977f45249ff5ae2082072e))
* **core,imap:** hide unexpunged \Deleted messages in views and counts ([#1182](https://github.com/godwit-email/godwit/issues/1182)) ([@seanodonnell](https://github.com/seanodonnell)) ([066dfea](https://github.com/godwit-email/godwit/commit/066dfeab7096e7d4a7501d5d89571387d0b9ae38))
* **core:** keep cached reply images after fetch timeout and stabilize flaky tests ([#1180](https://github.com/godwit-email/godwit/issues/1180)) ([@baranwang](https://github.com/baranwang)) ([e7051d7](https://github.com/godwit-email/godwit/commit/e7051d7a9fec6924e11d291f3ed0f1f57580a1d3))
* **graph:** fetch attachments without waiting for a full sync ([#1154](https://github.com/godwit-email/godwit/issues/1154)) ([@micw](https://github.com/micw)) ([cc80c8f](https://github.com/godwit-email/godwit/commit/cc80c8f84e8d9706bf6d777005f116f0998e874a))
* **imap:** ask for SPECIAL-USE attributes with LIST-STATUS ([#1129](https://github.com/godwit-email/godwit/issues/1129)) ([@ragokan](https://github.com/ragokan)) ([17fc15d](https://github.com/godwit-email/godwit/commit/17fc15d3a0b632de718d525242677e4a1b82cdd8))
* **linux:** enable primary tray activation and improve icon contrast ([#1150](https://github.com/godwit-email/godwit/issues/1150)) ([@micw](https://github.com/micw)) ([094fc27](https://github.com/godwit-email/godwit/commit/094fc27d55622e006748658459f3d5c2968d032a))
* **mail:** improve unread message visibility with bold text and a blue indicator ([#1168](https://github.com/godwit-email/godwit/issues/1168)) ([@micw](https://github.com/micw)) ([8a1afae](https://github.com/godwit-email/godwit/commit/8a1afaed59d35451097c7c9754c3881adf2b5732))
* **mail:** restore unread corner dot instead of left vertical stripe ([#1186](https://github.com/godwit-email/godwit/issues/1186)) ([@baranwang](https://github.com/baranwang)) ([e8fe027](https://github.com/godwit-email/godwit/commit/e8fe0271ecfd36408094f518ee17bb6416144cb9))
* **mailsync:** sync zoho folders whose modseq search matches nothing ([#1179](https://github.com/godwit-email/godwit/issues/1179)) ([@baranwang](https://github.com/baranwang)) ([3fe7270](https://github.com/godwit-email/godwit/commit/3fe7270eaa36813c032954509e708d1ce60d9cf8))
* **outbox:** submit due SMTP and Graph mail during incoming sync ([#1146](https://github.com/godwit-email/godwit/issues/1146)) ([@micw](https://github.com/micw)) ([5d3bd8d](https://github.com/godwit-email/godwit/commit/5d3bd8da8b461f875a7c1d521a691bdd64c76d55))
* **reader:** keep sender rows and recipient details stable while scrolling ([#1139](https://github.com/godwit-email/godwit/issues/1139)) ([@micw](https://github.com/micw)) ([6c6ddd7](https://github.com/godwit-email/godwit/commit/6c6ddd73808c4d5749cb60d5affe9efd11deb31a))
* **reader:** scroll wide mail sideways and ignore CSS rules with no selector ([#1127](https://github.com/godwit-email/godwit/issues/1127)) ([@yxzlwz](https://github.com/yxzlwz)) ([78c0ea5](https://github.com/godwit-email/godwit/commit/78c0ea540b1f452b298809df57efce3291ab7dd1)), refs [#936](https://github.com/godwit-email/godwit/issues/936)
* **reply:** bound the wait for quoted images and coalesce repeated clicks ([#1141](https://github.com/godwit-email/godwit/issues/1141)) ([@micw](https://github.com/micw)) ([0cc1bad](https://github.com/godwit-email/godwit/commit/0cc1badee7430a3d81772e68452d069955e99c82))
* **search:** preserve open filter controls during background updates ([#1144](https://github.com/godwit-email/godwit/issues/1144)) ([@micw](https://github.com/micw)) ([4ec1735](https://github.com/godwit-email/godwit/commit/4ec17353dfaa3abfaf47ba516b94326dfbc349aa))
* **settings:** keep label controls mounted during unrelated mail refreshes ([#1176](https://github.com/godwit-email/godwit/issues/1176)) ([@micw](https://github.com/micw)) ([d208270](https://github.com/godwit-email/godwit/commit/d208270a80335cec6f7d5d15164aa0996c5699be))
* **settings:** replace stale model suggestions when switching endpoints or refreshing ([#1137](https://github.com/godwit-email/godwit/issues/1137)) ([@micw](https://github.com/micw)) ([da62c84](https://github.com/godwit-email/godwit/commit/da62c84f8f1be4e3e5cd2bb7dc76d46d652d089d))
* **sync:** list mail by when it arrived, not its Date header ([#1164](https://github.com/godwit-email/godwit/issues/1164)) ([@yxzlwz](https://github.com/yxzlwz)) ([aea1b34](https://github.com/godwit-email/godwit/commit/aea1b343d8bdb4413591417273d3bf5bf04be39b))
* **sync:** show committed history before a long sync finishes ([#1147](https://github.com/godwit-email/godwit/issues/1147)) ([@micw](https://github.com/micw)) ([6a747d8](https://github.com/godwit-email/godwit/commit/6a747d81306ea1818e8c361657e0cfe897f8efe9))


### Performance Improvements

* **app:** defer the UI bump for queued message changes until refresh ([#1173](https://github.com/godwit-email/godwit/issues/1173)) ([@micw](https://github.com/micw)) ([1112e41](https://github.com/godwit-email/godwit/commit/1112e41b12e5ebfd606f906d87903fec2299192a))
* **app:** remake less of the window per change ([#1078](https://github.com/godwit-email/godwit/issues/1078)) ([@ragokan](https://github.com/ragokan)) ([e656097](https://github.com/godwit-email/godwit/commit/e6560974e48a81227d94186b8bda7609ed912908))
* **app:** skip no-op Bump on list scroll and unchanged list setItems ([#1126](https://github.com/godwit-email/godwit/issues/1126)) ([@seanodonnell](https://github.com/seanodonnell)) ([149cb07](https://github.com/godwit-email/godwit/commit/149cb07fe6afe7b7e010511337f2d42eb686a47a))
* **core:** identify the message changed by each security verdict ([#1175](https://github.com/godwit-email/godwit/issues/1175)) ([@micw](https://github.com/micw)) ([667eddf](https://github.com/godwit-email/godwit/commit/667eddf763858e59df965a481139268121cf247d))
* **core:** look up server locations by message ID for single downloads ([#1174](https://github.com/godwit-email/godwit/issues/1174)) ([@micw](https://github.com/micw)) ([da1124a](https://github.com/godwit-email/godwit/commit/da1124a65cf7aec54d76f857569a030e048096ce))

## [1.47.0](https://github.com/godwit-email/godwit/compare/v1.46.0...v1.47.0) (2026-12-17)


### Features

* **macos:** stay in the menu bar on ⌘Q, at login and when hidden ([#1076](https://github.com/godwit-email/godwit/issues/1076)) ([@ragokan](https://github.com/ragokan)) ([69fb0c3](https://github.com/godwit-email/godwit/commit/69fb0c32436349fcab4bc0de89a5273d4c9ad9d9))
* **reader:** translate mail subjects with the body ([#1110](https://github.com/godwit-email/godwit/issues/1110)) ([@baranwang](https://github.com/baranwang)) ([4b236c1](https://github.com/godwit-email/godwit/commit/4b236c10569bca7b4fa2726ef7e61610f42e5005))


### Bug Fixes

* **compose:** keep a group taken out of Cc out after switching to a SimpleLogin alias ([#1092](https://github.com/godwit-email/godwit/issues/1092)) ([@baranwang](https://github.com/baranwang)) ([2df72c8](https://github.com/godwit-email/godwit/commit/2df72c80375a42fc75c39ef010e0f07cb259defd)), refs [#1081](https://github.com/godwit-email/godwit/issues/1081)
* **compose:** switch account and bind a SimpleLogin alias in one write ([#1097](https://github.com/godwit-email/godwit/issues/1097)) ([@baranwang](https://github.com/baranwang)) ([c50dd73](https://github.com/godwit-email/godwit/commit/c50dd7375489318c0dafa75410a89bf679236aff)), refs [#1080](https://github.com/godwit-email/godwit/issues/1080)
* **contacts:** decode sender names in any charset ([#1117](https://github.com/godwit-email/godwit/issues/1117)) ([@baranwang](https://github.com/baranwang)) ([df35b7f](https://github.com/godwit-email/godwit/commit/df35b7fc693b8dd245bd2eb46f8ff8e634ec0457))
* **drafts:** list drafts a page at a time over the Local API ([#1095](https://github.com/godwit-email/godwit/issues/1095)) ([@baranwang](https://github.com/baranwang)) ([3522124](https://github.com/godwit-email/godwit/commit/352212403fd142ca5dd3d17532e11d934d63a8d3))
* **kit:** draw a page laid out unseen on linux ([#1116](https://github.com/godwit-email/godwit/issues/1116)) ([@baranwang](https://github.com/baranwang)) ([2e29765](https://github.com/godwit-email/godwit/commit/2e29765105ae2783a0d5bdb94ffc05071763c46e))
* **mail:** recognize a chinese authorization code in sign-in mail ([#1130](https://github.com/godwit-email/godwit/issues/1130)) ([@baranwang](https://github.com/baranwang)) ([a5298c2](https://github.com/godwit-email/godwit/commit/a5298c2d47f3396a90d2836b5a9cc7ae91f861db)), refs [#1128](https://github.com/godwit-email/godwit/issues/1128)
* **mcp:** invalidate send confirmation when its sender changes ([#1098](https://github.com/godwit-email/godwit/issues/1098)) ([@baranwang](https://github.com/baranwang)) ([411fd9d](https://github.com/godwit-email/godwit/commit/411fd9df0ec7882304d6c1c847574ce5adb60d4a)), refs [#1082](https://github.com/godwit-email/godwit/issues/1082)
* **mcp:** show the send confirmation as it will be mailed ([#1084](https://github.com/godwit-email/godwit/issues/1084)) ([#1099](https://github.com/godwit-email/godwit/issues/1099)) ([@baranwang](https://github.com/baranwang)) ([bcd6d18](https://github.com/godwit-email/godwit/commit/bcd6d18658736f3e92896709986d09c803adb3d6))
* **notify:** gather a batch of new mail into one notification on windows ([#1120](https://github.com/godwit-email/godwit/issues/1120)) ([@baranwang](https://github.com/baranwang)) ([3bc6f86](https://github.com/godwit-email/godwit/commit/3bc6f860e494583dfb7b26c3abd0efb6385270c2))
* **reader:** don't save a rebuilt copy when the original can't be read ([#1096](https://github.com/godwit-email/godwit/issues/1096)) ([@baranwang](https://github.com/baranwang)) ([71d2c88](https://github.com/godwit-email/godwit/commit/71d2c8893a93adfeca63329c625b59c844cd2288)), refs [#1085](https://github.com/godwit-email/godwit/issues/1085)
* **reader:** keep an existing file when a single attachment save fails ([#1086](https://github.com/godwit-email/godwit/issues/1086)) ([#1094](https://github.com/godwit-email/godwit/issues/1094)) ([@baranwang](https://github.com/baranwang)) ([e308ad8](https://github.com/godwit-email/godwit/commit/e308ad8806d05152d7373a5ecba5bd50780ee966))
* **reader:** select text visibly on a dark page on linux ([#1134](https://github.com/godwit-email/godwit/issues/1134)) ([@baranwang](https://github.com/baranwang)) ([1327101](https://github.com/godwit-email/godwit/commit/1327101524752787db9e0e430c257fb48c3a8d97)), refs [#1113](https://github.com/godwit-email/godwit/issues/1113)
* **reader:** stream attachment downloads to disk, lifting the 25 MiB limit ([#1102](https://github.com/godwit-email/godwit/issues/1102)) ([#1107](https://github.com/godwit-email/godwit/issues/1107)) ([@baranwang](https://github.com/baranwang)) ([5547dd5](https://github.com/godwit-email/godwit/commit/5547dd5889023d4774cb9eceecc1c4acb9cd71fb))
* **rpc:** retry replacing a token file that a reader holds open on windows ([#1119](https://github.com/godwit-email/godwit/issues/1119)) ([@baranwang](https://github.com/baranwang)) ([a87be56](https://github.com/godwit-email/godwit/commit/a87be560b256762676e5bbbec9eafc8aa4df7cfd))
* **settings:** prevent Add AI Service flicker and accidental dismissal ([#1093](https://github.com/godwit-email/godwit/issues/1093)) (@ZRdRy) ([ab11e4d](https://github.com/godwit-email/godwit/commit/ab11e4db84d4b3df0257d6e072c026ec743ba7a4))
* **simplelogin:** check the draft revision before making contacts ([#1100](https://github.com/godwit-email/godwit/issues/1100)) ([@baranwang](https://github.com/baranwang)) ([5cb22a4](https://github.com/godwit-email/godwit/commit/5cb22a48d6bf18c6d83359c9d1717d8e33d4b74b)), refs [#1083](https://github.com/godwit-email/godwit/issues/1083)
* **sync:** let folders swap names in one batch ([#1091](https://github.com/godwit-email/godwit/issues/1091)) ([@baranwang](https://github.com/baranwang)) ([790ad77](https://github.com/godwit-email/godwit/commit/790ad7703f8dca6fab04128ec2a0e39cbe69afb4)), refs [#1087](https://github.com/godwit-email/godwit/issues/1087)


### Performance Improvements

* **core:** wake and query less while the backend idles ([#1079](https://github.com/godwit-email/godwit/issues/1079)) ([@ragokan](https://github.com/ragokan)) ([d75bcc7](https://github.com/godwit-email/godwit/commit/d75bcc74db23bad26a9da8de1042c2ca31f1b91c))
* **imap:** skip unchanged folders via CONDSTORE and LIST-STATUS ([#1106](https://github.com/godwit-email/godwit/issues/1106)) ([@seanodonnell](https://github.com/seanodonnell)) ([f29f20c](https://github.com/godwit-email/godwit/commit/f29f20cc19018f385aae05241935e8bee99277e5))

## [1.46.0](https://github.com/godwit-email/godwit/compare/v1.45.1...v1.46.0) (2026-12-12)


### Features

* **accounts:** sign in to the sending server with its own username ([#1018](https://github.com/godwit-email/godwit/issues/1018)) ([f0d8662](https://github.com/godwit-email/godwit/commit/f0d8662e40d3950fa33ae25e2d06780e0aed5ec2))
* **applerelay:** show and answer Apple relay mail ([#1035](https://github.com/godwit-email/godwit/issues/1035)) ([c1ce5eb](https://github.com/godwit-email/godwit/commit/c1ce5eb5a4f07c0a423f18703b03d1ac0a88d94f))
* **macos:** Format menu and Message › Move to ([#1034](https://github.com/godwit-email/godwit/issues/1034)) ([3bc32f4](https://github.com/godwit-email/godwit/commit/3bc32f48693a204858d226b79381c5d30995a058))
* **macos:** full menu bar with Mail-style shortcuts ([#1023](https://github.com/godwit-email/godwit/issues/1023)) ([83086f3](https://github.com/godwit-email/godwit/commit/83086f324313568e5d9e2db36e11af1dcb5fa8e1))
* **mcp:** serve MCP over HTTP from the backend ([#1033](https://github.com/godwit-email/godwit/issues/1033)) ([4963dc9](https://github.com/godwit-email/godwit/commit/4963dc995148be581fbc7fcd04bb7e606c4a44e2))
* **reader:** reply to, reply all or forward a chosen message ([#1057](https://github.com/godwit-email/godwit/issues/1057)) ([71516ef](https://github.com/godwit-email/godwit/commit/71516ef5fb4a2aea6e6502faecea8aab7037f48b)), closes [#985](https://github.com/godwit-email/godwit/issues/985)


### Bug Fixes

* **app:** keep a page's scroll as it is made anew ([#1069](https://github.com/godwit-email/godwit/issues/1069)) ([ada7f17](https://github.com/godwit-email/godwit/commit/ada7f179e74d1feee8f7fee8216b0f037a5ce1fe))
* **cmd:** quit Godwit when its backend is asked to quit ([#1071](https://github.com/godwit-email/godwit/issues/1071)) ([6f952ce](https://github.com/godwit-email/godwit/commit/6f952ce9f2857769fe96650a6434dcdde29397ba))
* **imap:** import mail found below the UID cursor ([#1063](https://github.com/godwit-email/godwit/issues/1063)) ([ca93b58](https://github.com/godwit-email/godwit/commit/ca93b587b18eefed0ea8795ca7ef32e0f46efd00))
* **imap:** sync NetEase 163 mailboxes holding a multipart without parts ([#1061](https://github.com/godwit-email/godwit/issues/1061)) ([1d0c7b7](https://github.com/godwit-email/godwit/commit/1d0c7b70f4a240ff22dcaa4dc01efa9121a50f40))
* **kit:** keep every decoded bitmap within the GPU's texture size ([#1070](https://github.com/godwit-email/godwit/issues/1070)) ([3c59227](https://github.com/godwit-email/godwit/commit/3c592279778098aa20db4fb30dd27d8b6ed83297))
* **mail:** find more confirmation links ([#1044](https://github.com/godwit-email/godwit/issues/1044)) ([60d50d2](https://github.com/godwit-email/godwit/commit/60d50d2d286b2ef544a705632a8de0b7cab14783))
* **mail:** keep a malformed Message-ID as written ([#1064](https://github.com/godwit-email/godwit/issues/1064)) ([28613ac](https://github.com/godwit-email/godwit/commit/28613ac27071e041f7401532133941194beb8da3))
* **mail:** read a code under a strong hint line ([#1041](https://github.com/godwit-email/godwit/issues/1041)) ([9096b45](https://github.com/godwit-email/godwit/commit/9096b452d4d2a1ba4cfd8c27e4219d346a308b94))
* **rpc:** hold a stream's pump while the send queue is half full ([#1065](https://github.com/godwit-email/godwit/issues/1065)) ([6ad2564](https://github.com/godwit-email/godwit/commit/6ad256492b1df10dc1f0a0a0de2afbbd7a247365))
* **sync:** quieter Syncing…, IMAP stall watchdog, focus catch-up throttle ([#1072](https://github.com/godwit-email/godwit/issues/1072)) ([d877f01](https://github.com/godwit-email/godwit/commit/d877f0182367518ee831ec334d55ec2e9371a257))


### Performance Improvements

* **sync:** keep Watch alive across wakes and skip LIST on targeted IMAP syncs ([#1037](https://github.com/godwit-email/godwit/issues/1037)) ([9f34266](https://github.com/godwit-email/godwit/commit/9f34266af00c2a3d4f624d948e41e5ae05031618))

## [1.45.1](https://github.com/godwit-email/godwit/compare/v1.45.0...v1.45.1) (2026-12-08)


### Bug Fixes

* **ai:** send model service requests through the user's proxy ([#1022](https://github.com/godwit-email/godwit/issues/1022)) ([74a18fd](https://github.com/godwit-email/godwit/commit/74a18fd948687c597305a13047449696ec2bbcf0))
* **linux:** draw the compose and wit pages in an opaque web view ([#1025](https://github.com/godwit-email/godwit/issues/1025)) ([70d05cd](https://github.com/godwit-email/godwit/commit/70d05cd03056f2ab0dc1c0a0cafdcdd364c96dcb))
* **reader:** keep a laid-out body's opening text off the top corner ([#1028](https://github.com/godwit-email/godwit/issues/1028)) ([ecd1aec](https://github.com/godwit-email/godwit/commit/ecd1aeca948d1efc27082b1855c4b7e6386696f7)), closes [#1026](https://github.com/godwit-email/godwit/issues/1026)


### Performance Improvements

* **sync:** sync inbox first and publish inbox arrivals progressively ([#1024](https://github.com/godwit-email/godwit/issues/1024)) ([3e9582b](https://github.com/godwit-email/godwit/commit/3e9582ba231a44d46b24bbbb3b3726c63c03fe54))

## [1.45.0](https://github.com/godwit-email/godwit/compare/v1.44.0...v1.45.0) (2026-12-07)


### Features

* **app:** open mailto: links as Godwit's system mail app ([#1012](https://github.com/godwit-email/godwit/issues/1012)) ([58f8167](https://github.com/godwit-email/godwit/commit/58f81679f94a85ee2be393a3fceab24db736731f)), closes [#935](https://github.com/godwit-email/godwit/issues/935)
* **app:** show times in the system's 12- or 24-hour clock ([#1014](https://github.com/godwit-email/godwit/issues/1014)) ([139bec2](https://github.com/godwit-email/godwit/commit/139bec2d0a6c531fc75175b8696b395d1faa5d7c))
* **mail:** add unsubscribe to mail list context menu ([#1006](https://github.com/godwit-email/godwit/issues/1006)) ([b48c241](https://github.com/godwit-email/godwit/commit/b48c241429c490984fed0df3ee4511fa402f6e0e))
* **notifications:** allow muting new mail per account ([#1000](https://github.com/godwit-email/godwit/issues/1000)) ([876328f](https://github.com/godwit-email/godwit/commit/876328fff5f7c564344c39e705129c26ea5d365a))


### Bug Fixes

* **compose:** preserve quoted formatting and embedded images ([#1020](https://github.com/godwit-email/godwit/issues/1020)) ([b392f0f](https://github.com/godwit-email/godwit/commit/b392f0f29766efd23553ea2b434cc6cf1d84c02a))
* **reader:** keep a text body's first and last lines off the rounded corners ([#1011](https://github.com/godwit-email/godwit/issues/1011)) ([a280d71](https://github.com/godwit-email/godwit/commit/a280d71d71158b4ab5f5fee32c07d3aee99d4840)), closes [#993](https://github.com/godwit-email/godwit/issues/993)

## [1.44.0](https://github.com/godwit-email/godwit/compare/v1.43.0...v1.44.0) (2026-12-03)


### Features

* **accounts:** switch an Outlook IMAP account to Microsoft Graph in place ([#998](https://github.com/godwit-email/godwit/issues/998)) ([2762d00](https://github.com/godwit-email/godwit/commit/2762d0070c11cd62728313a1b4525192f4525632))
* **app:** move between sidebar and list by arrow ([#957](https://github.com/godwit-email/godwit/issues/957)) ([7995af0](https://github.com/godwit-email/godwit/commit/7995af01dce972bc1085477cbf66369512a12680))
* **compose:** open a draft's attachments on click ([#956](https://github.com/godwit-email/godwit/issues/956)) ([349041a](https://github.com/godwit-email/godwit/commit/349041ae81c90003f1a21131835dc4319a0dc176))
* **compose:** send as other addresses of an account ([#958](https://github.com/godwit-email/godwit/issues/958)) ([f521661](https://github.com/godwit-email/godwit/commit/f521661cd4182611433a75093189fe91917dbc43))
* **graph:** make Microsoft Graph Outlook's default, and retry refused IMAP logins ([#997](https://github.com/godwit-email/godwit/issues/997)) ([8eb830a](https://github.com/godwit-email/godwit/commit/8eb830a4b8a34f6d6720a9f8fc7dc47f2460a5fd))
* **identities:** show an identity as a mailbox ([#967](https://github.com/godwit-email/godwit/issues/967)) ([676c6cf](https://github.com/godwit-email/godwit/commit/676c6cf3816c4608be8bf40b9e9b76d68a1a9303))
* **mail:** persist collapsed nested sidebar folders ([#990](https://github.com/godwit-email/godwit/issues/990)) ([663d631](https://github.com/godwit-email/godwit/commit/663d6312c984ee68ad0bd6998bcbd47b89e325dd))
* **reader:** open the mail in Claude or Codex ([#950](https://github.com/godwit-email/godwit/issues/950)) ([aae9bc1](https://github.com/godwit-email/godwit/commit/aae9bc14ef8d58e0051e535035dc32f3e2c51a4d))
* **simplelogin:** send and read through aliases ([#970](https://github.com/godwit-email/godwit/issues/970)) ([d8f4432](https://github.com/godwit-email/godwit/commit/d8f4432cc2a57443cf076b71cba38358bd839ff2))
* **wit:** edit an existing draft ([#995](https://github.com/godwit-email/godwit/issues/995)) ([1b11bc9](https://github.com/godwit-email/godwit/commit/1b11bc956afe3977d80c9d09795e8b4d1d2ddf3b))
* **wit:** send while Wit answers or waits for approval; toasts in the corner ([#994](https://github.com/godwit-email/godwit/issues/994)) ([868d6ef](https://github.com/godwit-email/godwit/commit/868d6ef8db1dce6eb9e0ee5d8e10d8ea8b48f320))


### Bug Fixes

* **approvals:** bind edited draft args to the approval's draft ([#996](https://github.com/godwit-email/godwit/issues/996)) ([598023d](https://github.com/godwit-email/godwit/commit/598023dbfc633622f183831d3f3dda485c0287d4))

## [1.43.0](https://github.com/godwit-email/godwit/compare/v1.42.2...v1.43.0) (2026-12-02)


### Features

* **core:** keep a change journal the interface can ask ([#966](https://github.com/godwit-email/godwit/issues/966)) ([7c06dd0](https://github.com/godwit-email/godwit/commit/7c06dd09af3a1149f4a57f12296e5ed368459491))
* **perfbench:** add a reproducible benchmark harness ([#962](https://github.com/godwit-email/godwit/issues/962)) ([27faf9d](https://github.com/godwit-email/godwit/commit/27faf9d634a4eaa2bb29c65be7a4cae91bc70c12))


### Bug Fixes

* **app:** keep a saved account over an older load, and sync before mail tests start ([#986](https://github.com/godwit-email/godwit/issues/986)) ([e6faa48](https://github.com/godwit-email/godwit/commit/e6faa48f8994524525bd7d9a7b1d419cc398a841))
* **app:** read the folders when switching to one the list has not read ([#987](https://github.com/godwit-email/godwit/issues/987)) ([50f1499](https://github.com/godwit-email/godwit/commit/50f149917f3a1775f1d75ebc73f48a246bc95838))
* **onboarding:** let a failed oauth check go back to the provider list ([#983](https://github.com/godwit-email/godwit/issues/983)) ([8a3fa81](https://github.com/godwit-email/godwit/commit/8a3fa810b266f9c068d528830de76f58e5bff612))


### Performance Improvements

* **app:** show the mail list before the view counts, read counts less during sync ([#965](https://github.com/godwit-email/godwit/issues/965)) ([460160b](https://github.com/godwit-email/godwit/commit/460160b4a1463c45724c978043b2e8c3ea1fbdde))
* **core:** cache reply facts across view reads ([#976](https://github.com/godwit-email/godwit/issues/976)) ([4eff443](https://github.com/godwit-email/godwit/commit/4eff443007d5f473c71afd28a361df8bb591c0bb))
* **reader:** open a mail with one call, prefetch the next ([#973](https://github.com/godwit-email/godwit/issues/973)) ([8acb9e6](https://github.com/godwit-email/godwit/commit/8acb9e66aeb479fd67a1d631bf60585e4ad524a9))
* **store:** index the counts, starred lists and sender scans ([#968](https://github.com/godwit-email/godwit/issues/968)) ([db9b427](https://github.com/godwit-email/godwit/commit/db9b427b3c3ccc96cf6f36a3888b368216513156))
* **store:** keep mail bodies in their own table ([#977](https://github.com/godwit-email/godwit/issues/977)) ([265fbae](https://github.com/godwit-email/godwit/commit/265fbae02be8aeb1654a583dc45898b8c206fbb6))
* **store:** read beside the writer, by caller lane ([#972](https://github.com/godwit-email/godwit/issues/972)) ([396ad86](https://github.com/godwit-email/godwit/commit/396ad8694ca2821a69ba0423e2701ca98c9da2e7))
* **store:** store HTML bodies compressed with zstd ([#978](https://github.com/godwit-email/godwit/issues/978)) ([0ee625c](https://github.com/godwit-email/godwit/commit/0ee625c87d0814db1fd253840b405e613e8a720d))
* **sync:** run long background reads and writes in short chunks ([#961](https://github.com/godwit-email/godwit/issues/961)) ([13a91d3](https://github.com/godwit-email/godwit/commit/13a91d3aac04b27931e32536c83a6ccc4bab678a))
* **views:** read one thread's reply status and skip whole-table reads ([#974](https://github.com/godwit-email/godwit/issues/974)) ([82b0ef0](https://github.com/godwit-email/godwit/commit/82b0ef07c1bd285363271706acfdbdfe02a07c37))
* **web:** load one language and the Wit panel on demand ([#963](https://github.com/godwit-email/godwit/issues/963)) ([94b492c](https://github.com/godwit-email/godwit/commit/94b492c6179b7ca66969352af9c4f4a7d435fedc))

## [1.42.2](https://github.com/godwit-email/godwit/compare/v1.42.1...v1.42.2) (2026-12-02)


### Bug Fixes

* **report:** give bug reports the cause, a report button and a log on disk ([#952](https://github.com/godwit-email/godwit/issues/952)) ([b6efee5](https://github.com/godwit-email/godwit/commit/b6efee51c2105eeb18840192e6c32d55cb797ba3))
* **windows:** draw the window's own color where Windows has no Mica ([#980](https://github.com/godwit-email/godwit/issues/980)) ([ed069d8](https://github.com/godwit-email/godwit/commit/ed069d8ad225b15976a8413e13e26bcec42d5e86)), closes [#979](https://github.com/godwit-email/godwit/issues/979)

## [1.42.1](https://github.com/godwit-email/godwit/compare/v1.42.0...v1.42.1) (2026-12-01)


### Bug Fixes

* **kit:** stop the overlay enter table from keeping every App alive ([#945](https://github.com/godwit-email/godwit/issues/945)) ([b6d54f3](https://github.com/godwit-email/godwit/commit/b6d54f3bd5c137ba3243aa651454822b6e6e1343))
* **reader:** lift unreadable text in mail with its own dark styles ([#944](https://github.com/godwit-email/godwit/issues/944)) ([5574d1e](https://github.com/godwit-email/godwit/commit/5574d1eed1d6b4cfbc68e941bf302322dada9354))
* **reader:** open unnamed forwarded messages as .eml ([#943](https://github.com/godwit-email/godwit/issues/943)) ([69b2ce9](https://github.com/godwit-email/godwit/commit/69b2ce90bf88825692416cb125c4faf1871b7361)), closes [#942](https://github.com/godwit-email/godwit/issues/942)

## [1.42.0](https://github.com/godwit-email/godwit/compare/v1.41.0...v1.42.0) (2026-11-30)


### Features

* **list:** keep the open mail in the unread list ([#924](https://github.com/godwit-email/godwit/issues/924)) ([d3874cb](https://github.com/godwit-email/godwit/commit/d3874cbadafe5abe7cc5d29d540d14ea1f5f0af7))
* **mail:** drag emails to sidebar folders and stay at top on new mail ([#918](https://github.com/godwit-email/godwit/issues/918)) ([7f106d8](https://github.com/godwit-email/godwit/commit/7f106d860f3311b3a83fb0a480c298db752d7512))
* **mcp:** limit the mcp role to chosen accounts, folders and labels ([#934](https://github.com/godwit-email/godwit/issues/934)) ([19e00ad](https://github.com/godwit-email/godwit/commit/19e00ad5460fbe5f0db1f51e1342781f0504d109))


### Bug Fixes

* **views:** offer every folder and Gmail label in folder conditions ([#923](https://github.com/godwit-email/godwit/issues/923)) ([ae7fc91](https://github.com/godwit-email/godwit/commit/ae7fc9196fa2620b09f5dde29581ef63d496ad76))


### Performance Improvements

* **mail:** optimistically hide deleted rows and speed up reload queries ([#927](https://github.com/godwit-email/godwit/issues/927)) ([3b65654](https://github.com/godwit-email/godwit/commit/3b65654cb78e828b704425ad5e5848d241aca1a3))

## [1.41.0](https://github.com/godwit-email/godwit/compare/v1.40.2...v1.41.0) (2026-11-29)


### Features

* **compose:** attach files dropped on the compose window ([#906](https://github.com/godwit-email/godwit/issues/906)) ([b115075](https://github.com/godwit-email/godwit/commit/b115075f2dccd7b0bff7f804b81700c4ce443716)), closes [#892](https://github.com/godwit-email/godwit/issues/892)
* **compose:** pick the signature of a mail ([#911](https://github.com/godwit-email/godwit/issues/911)) ([166807e](https://github.com/godwit-email/godwit/commit/166807e72b7bea6abb364cc8eac4a1ea99287145))
* **compose:** put images in the message body ([#907](https://github.com/godwit-email/godwit/issues/907)) ([0f97add](https://github.com/godwit-email/godwit/commit/0f97add7f984c0912cb923e7add8e588dce2fa4a))
* **macos:** leave the Dock while the main window is closed ([#904](https://github.com/godwit-email/godwit/issues/904)) ([38de639](https://github.com/godwit-email/godwit/commit/38de6398d6e8d805184fb41215ff13e8222064d2)), closes [#898](https://github.com/godwit-email/godwit/issues/898)
* **reader:** reply with ⌘R and reply all with ⇧⌘R ([#910](https://github.com/godwit-email/godwit/issues/910)) ([ce19ee2](https://github.com/godwit-email/godwit/commit/ce19ee24583adc9509fcf30d24fe84433d703544))
* **sidebar:** list every account's drafts under Starred ([#925](https://github.com/godwit-email/godwit/issues/925)) ([67a7d6a](https://github.com/godwit-email/godwit/commit/67a7d6ae61089fef315634fbe4e216f44b04b8dd)), closes [#883](https://github.com/godwit-email/godwit/issues/883)


### Bug Fixes

* **macos:** avoid main-thread launch block and ObjC/window lifecycle crashes ([#912](https://github.com/godwit-email/godwit/issues/912)) ([87aa3a0](https://github.com/godwit-email/godwit/commit/87aa3a0ac4849e68c21409f691f9a0ea8d7b7d78))
* **mail:** ignore bytes outside the base64 alphabet when decoding a part ([#922](https://github.com/godwit-email/godwit/issues/922)) ([58c93b0](https://github.com/godwit-email/godwit/commit/58c93b0ced62cb78e85420e2dbe05792dea9344f))
* **oauth:** send token requests through the user's proxy ([#914](https://github.com/godwit-email/godwit/issues/914)) ([8fe03c8](https://github.com/godwit-email/godwit/commit/8fe03c8b5115a01d0405d5c5233690fd6d3e443d))
* **proxy:** support https and socks5h proxies and fetch the model catalog through the proxy ([#916](https://github.com/godwit-email/godwit/issues/916)) ([588e0b3](https://github.com/godwit-email/godwit/commit/588e0b3a4cbbd9e61ed5bb26063fc01e1107d301))


### Performance Improvements

* **avatars:** look up a sender's address-book component by address ([#903](https://github.com/godwit-email/godwit/issues/903)) ([128ef49](https://github.com/godwit-email/godwit/commit/128ef49d701b07b81935db3cec732bbf6732de06)), closes [#864](https://github.com/godwit-email/godwit/issues/864)

## [1.40.2](https://github.com/godwit-email/godwit/compare/v1.40.1...v1.40.2) (2026-11-26)


### Bug Fixes

* **reader:** reuse body views and wait for paint when switching mail ([#899](https://github.com/godwit-email/godwit/issues/899)) ([b5aa2d8](https://github.com/godwit-email/godwit/commit/b5aa2d83d5a621313dd8f2381728546fa22cd12f))

## [1.40.1](https://github.com/godwit-email/godwit/compare/v1.40.0...v1.40.1) (2026-11-25)


### Bug Fixes

* **graph:** treat a page link with the default port as the same host ([#889](https://github.com/godwit-email/godwit/issues/889)) ([07eceec](https://github.com/godwit-email/godwit/commit/07eceecd84bfd54edbd97cbe2754f7cfe2485efd)), closes [#888](https://github.com/godwit-email/godwit/issues/888)
* **imap:** reconnect closed session and back off Sent archiving ([#897](https://github.com/godwit-email/godwit/issues/897)) ([d76baf3](https://github.com/godwit-email/godwit/commit/d76baf34116dd753e5fe6367e7cdb0afd8ebc656))

## [1.40.0](https://github.com/godwit-email/godwit/compare/v1.39.4...v1.40.0) (2026-11-23)


### Features

* **app:** mark the view's mail read from the list's own space ([#824](https://github.com/godwit-email/godwit/issues/824)) ([e8ac977](https://github.com/godwit-email/godwit/commit/e8ac9770668c8bc82cb696cc4fa522507d4fc70b))
* **compose:** native date and time picker for send later ([#881](https://github.com/godwit-email/godwit/issues/881)) ([517604b](https://github.com/godwit-email/godwit/commit/517604b9bb91a675d848ff6da9c6c42f2127242b))
* **compose:** remember the send time when editing scheduled mail ([#832](https://github.com/godwit-email/godwit/issues/832)) ([22914ba](https://github.com/godwit-email/godwit/commit/22914baab96fb73f0db3ae42957d2a5c5bfe2c4b))
* **reader:** attachment downloads, with drag-out of cached attachments (ADR 0044) ([#844](https://github.com/godwit-email/godwit/issues/844)) ([0893625](https://github.com/godwit-email/godwit/commit/08936255cbd4d68154fae352666d7b4ebac40e56))
* **views:** reply dates and urgency sorting ([#866](https://github.com/godwit-email/godwit/issues/866)) ([c6339e5](https://github.com/godwit-email/godwit/commit/c6339e58bcc506c483c75e66004372d4dac87c52))


### Bug Fixes

* **compose:** keep a scheduled draft taken back unchanged ([#868](https://github.com/godwit-email/godwit/issues/868)) ([eb3d781](https://github.com/godwit-email/godwit/commit/eb3d781de2480c9809bad56ecc090c5ef417edd2)), closes [#863](https://github.com/godwit-email/godwit/issues/863)
* **compose:** put the signature above the quote in replies and forwards ([#831](https://github.com/godwit-email/godwit/issues/831)) ([d31c22d](https://github.com/godwit-email/godwit/commit/d31c22d02968083b2418c135163f31e030f51d1b)), closes [#813](https://github.com/godwit-email/godwit/issues/813)
* **compose:** show what a send would go to after the draft changes behind the window ([#869](https://github.com/godwit-email/godwit/issues/869)) ([c22c7ac](https://github.com/godwit-email/godwit/commit/c22c7ac44393d8d1665905f640176ed1cd1fee19))
* **conn:** keep a trace's numbers only where IMAP puts a protocol field ([#880](https://github.com/godwit-email/godwit/issues/880)) ([e1f28dc](https://github.com/godwit-email/godwit/commit/e1f28dca8b8317b3c17876548edae1517244f616))
* **jmap:** keep mail outside the window when the state cursor expires ([#872](https://github.com/godwit-email/godwit/issues/872)) ([c5101c5](https://github.com/godwit-email/godwit/commit/c5101c5401ac64d4501b44a9d39b7f9a9bf27342))
* **mail:** decode split and quoted encoded words in names and subjects ([#886](https://github.com/godwit-email/godwit/issues/886)) ([ddf0075](https://github.com/godwit-email/godwit/commit/ddf0075e9533fa45a25e3a87d53ead22f76bf8f7)), closes [#882](https://github.com/godwit-email/godwit/issues/882)
* **mail:** keep remote images off for mail that is also in Junk ([#871](https://github.com/godwit-email/godwit/issues/871)) ([5f0ad8c](https://github.com/godwit-email/godwit/commit/5f0ad8c2005b54fef62b0bd0386046fccd68e6fd))
* **outbox:** give retry now its own queued-only guard ([#857](https://github.com/godwit-email/godwit/issues/857)) ([#870](https://github.com/godwit-email/godwit/issues/870)) ([03163e4](https://github.com/godwit-email/godwit/commit/03163e461734d22a1d3c6ad98b964bfbd04e0136))
* **reader:** fold the quoted reply of an Outlook mail ([#885](https://github.com/godwit-email/godwit/issues/885)) ([d3aef07](https://github.com/godwit-email/godwit/commit/d3aef07dae9bab7e855fb28582dc199290fd8813)), closes [#807](https://github.com/godwit-email/godwit/issues/807)
* **settings:** say a login item waiting for approval in words ([#876](https://github.com/godwit-email/godwit/issues/876)) ([4cc70d6](https://github.com/godwit-email/godwit/commit/4cc70d6811f4da19c4d4cdb5c580d4aef554a33d)), closes [#875](https://github.com/godwit-email/godwit/issues/875)
* **signature:** don't retry a failed save over a newer edit ([#867](https://github.com/godwit-email/godwit/issues/867)) ([09ec469](https://github.com/godwit-email/godwit/commit/09ec469e857dcfdeb29911ba1ea5610e61d84d32)), closes [#862](https://github.com/godwit-email/godwit/issues/862)
* **sync:** delete gone folders before storing new ones ([#874](https://github.com/godwit-email/godwit/issues/874)) ([d6ee6b9](https://github.com/godwit-email/godwit/commit/d6ee6b92e3006d0c5ed4cf05f1c2f196421a95df)), closes [#860](https://github.com/godwit-email/godwit/issues/860)
* **translate:** find and mask values across HTML text nodes ([#873](https://github.com/godwit-email/godwit/issues/873)) ([2a53aff](https://github.com/godwit-email/godwit/commit/2a53aff6754477505f4b9112108bc62c25aa2c43))

## [1.39.4](https://github.com/godwit-email/godwit/compare/v1.39.3...v1.39.4) (2026-11-22)


### Bug Fixes

* **compose:** keep the word before the caret when a rangeless replacement is punctuation only ([#823](https://github.com/godwit-email/godwit/issues/823)) ([8e44967](https://github.com/godwit-email/godwit/commit/8e44967203ac28d38f3a924518b3703e747022e4))
* **mail:** keep flex layout properties in received html ([#830](https://github.com/godwit-email/godwit/issues/830)) ([8ff5f27](https://github.com/godwit-email/godwit/commit/8ff5f279fd0f670817ca39ae7f8f09c40e9a35b5))
* **ui:** say 只收信 and keep text on the red fill white in the dark ([#819](https://github.com/godwit-email/godwit/issues/819)) ([5ce2a12](https://github.com/godwit-email/godwit/commit/5ce2a12d356d227f99da74c6f342858b4162e368))

## [1.39.3](https://github.com/godwit-email/godwit/compare/v1.39.2...v1.39.3) (2026-11-18)


### Bug Fixes

* **compose:** only apply a rangeless autocorrect to the word it corrects ([#817](https://github.com/godwit-email/godwit/issues/817)) ([fc9a5e5](https://github.com/godwit-email/godwit/commit/fc9a5e54c3996b02b010bf746c41a285231125c0))

## [1.39.2](https://github.com/godwit-email/godwit/compare/v1.39.1...v1.39.2) (2026-11-17)


### Bug Fixes

* **conn:** offer RSA key exchange to mail servers without ECDHE ([#810](https://github.com/godwit-email/godwit/issues/810)) ([bf0ec01](https://github.com/godwit-email/godwit/commit/bf0ec0165649ffe38c2d6ed8abc8c48d623de51c))

## [1.39.1](https://github.com/godwit-email/godwit/compare/v1.39.0...v1.39.1) (2026-11-16)


### Bug Fixes

* **report:** keep the whole masked imap trace in error reports ([#806](https://github.com/godwit-email/godwit/issues/806)) ([04eaf10](https://github.com/godwit-email/godwit/commit/04eaf106144f1a82fd873da4e076f833933634eb))

## [1.39.0](https://github.com/godwit-email/godwit/compare/v1.38.0...v1.39.0) (2026-11-15)


### Features

* **cmd:** opt-in encrypted file keyring for headless servers ([#786](https://github.com/godwit-email/godwit/issues/786)) ([a956c56](https://github.com/godwit-email/godwit/commit/a956c56c1da7fc5e3f3317aba13fa702d01de4af))
* **compose:** send later, at a chosen date and time ([#788](https://github.com/godwit-email/godwit/issues/788)) ([c468efa](https://github.com/godwit-email/godwit/commit/c468efa6db8ddaeb3392f4fed4fe6c43eb8d8346))
* **drafts:** mark drafts a program wrote, with Approve and send ([#787](https://github.com/godwit-email/godwit/issues/787)) ([227214c](https://github.com/godwit-email/godwit/commit/227214c0f402aaf773e872c0a2483ffc8e8b4648))

## [1.38.0](https://github.com/godwit-email/godwit/compare/v1.37.0...v1.38.0) (2026-11-15)


### Features

* judge with magpie's decision models; name models in Godwit's words ([#790](https://github.com/godwit-email/godwit/issues/790)) ([af4b17a](https://github.com/godwit-email/godwit/commit/af4b17ab3b345cccc1a6699c55c380e38fd4f8a1))
* **mcp:** list views and their threads, read-only ([#785](https://github.com/godwit-email/godwit/issues/785)) ([aea0537](https://github.com/godwit-email/godwit/commit/aea0537a077de7295afb29e5f79744f264310b22))
* **ui:** one design scale for the native kit and web pages ([#791](https://github.com/godwit-email/godwit/issues/791)) ([fbc93a0](https://github.com/godwit-email/godwit/commit/fbc93a0c4eb09e30c216d9fd78dd76f82f85a8fa))


### Bug Fixes

* **cmd:** keep the backend out of the Dock when Godwit is reopened ([#796](https://github.com/godwit-email/godwit/issues/796)) ([c90047f](https://github.com/godwit-email/godwit/commit/c90047fcaabfc632840856d1d7ca04ece70279c1)), closes [#793](https://github.com/godwit-email/godwit/issues/793)

## [1.37.0](https://github.com/godwit-email/godwit/compare/v1.36.0...v1.37.0) (2026-11-14)


### Features

* **app:** remember which sidebar accounts are unfolded ([#769](https://github.com/godwit-email/godwit/issues/769)) ([0e45fe3](https://github.com/godwit-email/godwit/commit/0e45fe3f2003487023b4a8fb14786123b801902c)), closes [#704](https://github.com/godwit-email/godwit/issues/704)
* connect magpie to Godwit as an agent (ADR 0041) ([#784](https://github.com/godwit-email/godwit/issues/784)) ([cf8f954](https://github.com/godwit-email/godwit/commit/cf8f95497af3ba36b4cf348b6cbc1ccf6ba3de5b))
* **i18n:** add Polish ([#775](https://github.com/godwit-email/godwit/issues/775)) ([cf55cb9](https://github.com/godwit-email/godwit/commit/cf55cb97e366940f1eee0e231a276a4fa6ed2517))
* **labels:** add cyan, indigo, emerald and fuchsia label colors ([#770](https://github.com/godwit-email/godwit/issues/770)) ([9983576](https://github.com/godwit-email/godwit/commit/99835764dac412ab6f106f063061e77f71bc5c46))


### Bug Fixes

* **app:** keep a block made while a load is under way ([#781](https://github.com/godwit-email/godwit/issues/781)) ([bf3995e](https://github.com/godwit-email/godwit/commit/bf3995e5da0db3c0185117db51759d5bc5dbc50f))
* **app:** stop an empty unread list from paging the mail in ([#779](https://github.com/godwit-email/godwit/issues/779)) ([dca3c78](https://github.com/godwit-email/godwit/commit/dca3c786a317b72994fd14603303293d1dc36e7f))
* **cmd:** stop a mygo dev backend once its interface goes ([#783](https://github.com/godwit-email/godwit/issues/783)) ([0db940b](https://github.com/godwit-email/godwit/commit/0db940ba23bb5ee14eb630ee7ba1c5b3f7ec477f))
* **codes:** keep the sign-in code card while the pointer rests on it ([#757](https://github.com/godwit-email/godwit/issues/757)) ([097d5e4](https://github.com/godwit-email/godwit/commit/097d5e4351a86f1226c9e2b922ee2d6eeda4b82d))
* **core:** don't count a quitting interface against the next one's quit ([#773](https://github.com/godwit-email/godwit/issues/773)) ([e957325](https://github.com/godwit-email/godwit/commit/e957325631fad9c7095401871ad3069d1c5e28d3))
* **i18n:** add the four Polish label color names ([#778](https://github.com/godwit-email/godwit/issues/778)) ([f18ff2b](https://github.com/godwit-email/godwit/commit/f18ff2b35159c63acdb226a39138c1c5f8733b45))
* **mailsync:** await the claim of a move whose reply was lost on EWS ([#759](https://github.com/godwit-email/godwit/issues/759)) ([cf46b23](https://github.com/godwit-email/godwit/commit/cf46b23ebc92dd7140ab53a8edd672d72c88e3b8))
* name the step and the server of a sync that timed out ([#772](https://github.com/godwit-email/godwit/issues/772)) ([10a03fa](https://github.com/godwit-email/godwit/commit/10a03fa8b7cca44b06e9141eb9605a46ee5da8bc))
* **reader:** fold quotes on the rendered body, following the mail's stylesheet ([#713](https://github.com/godwit-email/godwit/issues/713)) ([#771](https://github.com/godwit-email/godwit/issues/771)) ([160322e](https://github.com/godwit-email/godwit/commit/160322e9c962dc1a94b726e6ba4b403fbf43f88d))

## [1.36.0](https://github.com/godwit-email/godwit/compare/v1.35.0...v1.36.0) (2026-11-13)


### Features

* **contacts:** read-only CardDAV address book sync ([#712](https://github.com/godwit-email/godwit/issues/712)) ([44fcd09](https://github.com/godwit-email/godwit/commit/44fcd094199d4beda234b3135c339dd9a6edc74f))
* move mail engine into backend process and turn UI into Local API client ([#714](https://github.com/godwit-email/godwit/issues/714)) ([#742](https://github.com/godwit-email/godwit/issues/742)) ([1c37767](https://github.com/godwit-email/godwit/commit/1c37767373da2d00eacc820561558ebb4598b252))
* **reader:** display valid inline data:image bitmaps in mail bodies ([#743](https://github.com/godwit-email/godwit/issues/743)) ([b590914](https://github.com/godwit-email/godwit/commit/b5909144bcc3264db70b411aaf6459ad96e74e43)), closes [#706](https://github.com/godwit-email/godwit/issues/706)


### Bug Fixes

* **imap:** fail the connection when a FETCH literal read stalls ([#752](https://github.com/godwit-email/godwit/issues/752)) ([205db1b](https://github.com/godwit-email/godwit/commit/205db1b05ef5a983803483ce269d1979e8ae5176))
* **imap:** parse iCloud body structures with a double space ([#748](https://github.com/godwit-email/godwit/issues/748)) ([77b2928](https://github.com/godwit-email/godwit/commit/77b292838784f2a34ae249c75aedcfcc9f21f43d))
* **imap:** preserve connection errors after ID list replies ([#753](https://github.com/godwit-email/godwit/issues/753)) ([db7debd](https://github.com/godwit-email/godwit/commit/db7debddaf86ddbd3fcb9fc09d8103f39b2e20f3))
* issues found regressing main after the backend split ([#754](https://github.com/godwit-email/godwit/issues/754)) ([2fb74c1](https://github.com/godwit-email/godwit/commit/2fb74c1abe1ed399640d58fb33be7d4d348fdf5b))
* **reader:** load body images and avatars on windows ([#751](https://github.com/godwit-email/godwit/issues/751)) ([decc222](https://github.com/godwit-email/godwit/commit/decc2223b3cf2857262d7561f899794c89edd435))

## [1.35.0](https://github.com/godwit-email/godwit/compare/v1.34.0...v1.35.0) (2026-11-12)


### Features

* **ews:** add an EWS backend for on-premises Exchange (experimental) ([#666](https://github.com/godwit-email/godwit/issues/666)) ([08cbfb6](https://github.com/godwit-email/godwit/commit/08cbfb6f81257186e017c488043c94af77357ff0))
* **gmailapi:** add an experimental Gmail REST API backend ([#677](https://github.com/godwit-email/godwit/issues/677)) ([0bdd3d4](https://github.com/godwit-email/godwit/commit/0bdd3d4fef570a1c4c3fa6e8c5acaff5464360b8))
* **graph:** add a Microsoft Graph receiving backend for Outlook (experimental) ([#676](https://github.com/godwit-email/godwit/issues/676)) ([6c176a9](https://github.com/godwit-email/godwit/commit/6c176a9643b9fcaaf0cd53bcb5400631c360e820))
* **images:** delete cached images that go unread for a number of days ([#679](https://github.com/godwit-email/godwit/issues/679)) ([0cfedfc](https://github.com/godwit-email/godwit/commit/0cfedfc20abb1d665fb18301e341e12a2a6cf556))
* **jmap:** send mail over JMAP EmailSubmission instead of SMTP ([#673](https://github.com/godwit-email/godwit/issues/673)) ([59b48f0](https://github.com/godwit-email/godwit/commit/59b48f057d0a73f4e0326d376850fcb9a1042a3c))
* **reader:** an option to fold the quoted text of a mail behind a button ([#683](https://github.com/godwit-email/godwit/issues/683)) ([7d732a5](https://github.com/godwit-email/godwit/commit/7d732a5a27a2633e0ffc7998b44628f27a30d3eb))
* **settings:** choose the sidebar's section order, what leads a list row, and the reading width ([#678](https://github.com/godwit-email/godwit/issues/678)) ([6dd4ac7](https://github.com/godwit-email/godwit/commit/6dd4ac77114e3d6b13546625f536062108867afb))
* **settings:** replace Light background with a Background sync choice ([#703](https://github.com/godwit-email/godwit/issues/703)) ([2bf0b05](https://github.com/godwit-email/godwit/commit/2bf0b05e2e085889abb88bdf5e6368b037f1b675))


### Bug Fixes

* **avatar:** draw a sender's logo on the mark tile ([#674](https://github.com/godwit-email/godwit/issues/674)) ([d9db210](https://github.com/godwit-email/godwit/commit/d9db210d7ceb3f02b771062f8c34426f7cab6d1e))
* **backend:** decouple mailsync move cursor and make IMAP COPY fallback idempotent ([#689](https://github.com/godwit-email/godwit/issues/689)) ([e78eb30](https://github.com/godwit-email/godwit/commit/e78eb309b9b69597ace00b727cc0eedfdde62132))
* **graph:** a 5xx other than throttling leaves a send uncertain ([#681](https://github.com/godwit-email/godwit/issues/681)) ([47e4b30](https://github.com/godwit-email/godwit/commit/47e4b30b9ff2fe4805709cb6b472e7717b5cb319))
* handle compose load errors, reader save/temp cleanup, and missing rules ([#693](https://github.com/godwit-email/godwit/issues/693)) ([8020649](https://github.com/godwit-email/godwit/commit/80206490ce41b37fa5e0833e7a31708998e769a8))
* **jmap,gmailapi:** bound receiving HTTP requests so a silent server can't hold the sync lock ([#690](https://github.com/godwit-email/godwit/issues/690)) ([88f7ef0](https://github.com/godwit-email/godwit/commit/88f7ef056172375d549cd5036297bc1355ef3ecd))
* **mailsync:** count only server refusals toward MaxAttempts ([#694](https://github.com/godwit-email/godwit/issues/694)) ([a8e885f](https://github.com/godwit-email/godwit/commit/a8e885f4eb0cfe9f874c3936dce9b85678465a70))
* **reader:** keep the shown thread until the next body is sized, and time body loads ([#682](https://github.com/godwit-email/godwit/issues/682)) ([d61170c](https://github.com/godwit-email/godwit/commit/d61170c514e4dc96f1e584d9c90ba66789d4942c))
* **reader:** reload avatars after the trusted list or settings invalidate them ([#701](https://github.com/godwit-email/godwit/issues/701)) ([def4a67](https://github.com/godwit-email/godwit/commit/def4a679e6c90c9418689c3fc6646d86dd681053))
* resolve Wit approval deadlock, crash recovery, and sync stalls ([#684](https://github.com/godwit-email/godwit/issues/684)) ([08d23ed](https://github.com/godwit-email/godwit/commit/08d23eda32ca6f015a1cb3cb1800287f82ee959d))
* **rpcbind:** audit send settings and extension grants on the full role ([#691](https://github.com/godwit-email/godwit/issues/691)) ([18f22ce](https://github.com/godwit-email/godwit/commit/18f22ce3c74c8e251a1437737cbcf76170704cf4))


### Performance Improvements

* **store:** index messages(account_id, date DESC, id DESC) and set WAL synchronous=NORMAL ([#692](https://github.com/godwit-email/godwit/issues/692)) ([ef4248c](https://github.com/godwit-email/godwit/commit/ef4248c2d845ccbffbcdcc7c1178a41ea9c4065a))

## [1.34.0](https://github.com/godwit-email/godwit/compare/v1.33.0...v1.34.0) (2026-11-10)


### Features

* **backend:** POP3 收信后端（实验性） ([#632](https://github.com/godwit-email/godwit/issues/632)) ([68ae8f7](https://github.com/godwit-email/godwit/commit/68ae8f7bb2e07c82bd4672c3a16f68746321bbb7))
* **skills:** create reusable skills and run mail skills in Wit ([#633](https://github.com/godwit-email/godwit/issues/633)) ([9070251](https://github.com/godwit-email/godwit/commit/90702515f85be0a47405fb1a2bdfcc2e35476a8d))
* **sync:** sync the inbox only while the window is in the background ([#619](https://github.com/godwit-email/godwit/issues/619)) ([55fab41](https://github.com/godwit-email/godwit/commit/55fab415e4b30a321144f3400c1c82393251fa42))


### Bug Fixes

* **reader:** match inline image Content-IDs regardless of case ([#626](https://github.com/godwit-email/godwit/issues/626)) ([780b9ea](https://github.com/godwit-email/godwit/commit/780b9eadf9d24cb3749eba37f6ac87c25efb5566))
* **sync:** say the server refused an OAuth sign-in, and log why ([#624](https://github.com/godwit-email/godwit/issues/624)) ([90fccd8](https://github.com/godwit-email/godwit/commit/90fccd812eb99d143f463e1bb6e4ef49f3fa4641))

## [1.33.0](https://github.com/godwit-email/godwit/compare/v1.32.0...v1.33.0) (2026-11-10)


### ⚠ BREAKING CHANGES

* the local API's account fields change shape. AccountInput, Account and ServerSettings drop IMAPHost, IMAPPort, IMAPSecurity, SMTPHost, SMTPPort and SMTPSecurity for Receiving and Sending, each {Protocol, Host, Port, Security}. Migrate by moving IMAPHost/IMAPPort/IMAPSecurity into Receiving.Host/Port/Security and SMTPHost/SMTPPort/SMTPSecurity into Sending.Host/Port/Security; Protocol may stay empty on input and reads back as "imap" and "smtp". DetectProvider and ListProviders return providers whose IMAP, SMTP and Login fields are now Entries, a list of {Protocol, Host, Port, Security, Login}.

### Features

* **core:** Options.Keyring lets a shell supply the keychain ([#615](https://github.com/godwit-email/godwit/issues/615)) ([c1b3ae3](https://github.com/godwit-email/godwit/commit/c1b3ae3f17ce2d13411e7c1abc07ec2051f16397))
* **macos:** add Sync all and Compose to the Dock menu ([#591](https://github.com/godwit-email/godwit/issues/591)) ([2d75086](https://github.com/godwit-email/godwit/commit/2d75086dd60e837e430d14efbad4a813317d7dfc))
* protocol backends — move IMAP/SMTP behind the seam, add JMAP (experimental) ([#613](https://github.com/godwit-email/godwit/issues/613)) ([91447bc](https://github.com/godwit-email/godwit/commit/91447bce06b04d22390f304f61988ac6394e43fa))
* **reader:** batch-save attachments and remember last save directory ([#616](https://github.com/godwit-email/godwit/issues/616)) ([34bf763](https://github.com/godwit-email/godwit/commit/34bf763f42e93976f1f565da035039ef2130f777))
* **settings:** move the JMAP switch to a Labs page ([#622](https://github.com/godwit-email/godwit/issues/622)) ([a398bd5](https://github.com/godwit-email/godwit/commit/a398bd5e6d179c30343801f3d4f338723032f8bd))


### Bug Fixes

* **onboarding:** add Fastmail's provider mark ([#623](https://github.com/godwit-email/godwit/issues/623)) ([24039c7](https://github.com/godwit-email/godwit/commit/24039c794600a48a4f5e42e07536db7650e10cc0))
* **report:** keep literal sizes and IMAP words in the masked IMAP trace ([290c304](https://github.com/godwit-email/godwit/commit/290c3041419e47e20188875d8b7bf03d5a64bc7d))
* **report:** keep literal sizes and IMAP words in the masked IMAP trace ([588a022](https://github.com/godwit-email/godwit/commit/588a0226cd89404e26d677e29f7ce899497ff1cd))
* **report:** preserve masked trace provenance ([f3a58e6](https://github.com/godwit-email/godwit/commit/f3a58e65814c95acbae29b49e9ca33ef7c2102f7))


### Documentation

* note that Release-As needs a commit that changes files ([#621](https://github.com/godwit-email/godwit/issues/621)) ([db74295](https://github.com/godwit-email/godwit/commit/db742958900764bb8550ed56e2004b7a8553ba62))

## [1.32.0](https://github.com/godwit-email/godwit/compare/v1.31.0...v1.32.0) (2026-11-09)


### Features

* **accounts:** add an account as receive-only when only SMTP fails ([#576](https://github.com/godwit-email/godwit/issues/576)) ([f3273cc](https://github.com/godwit-email/godwit/commit/f3273cc15a98343f0ea55ca39c166a8205ca81a7))
* **outlook:** send through Microsoft Graph when SMTP AUTH is disabled ([#577](https://github.com/godwit-email/godwit/issues/577)) ([a59994f](https://github.com/godwit-email/godwit/commit/a59994f24c6eb69e3400c4e870290c374c64bf46))

## [1.31.0](https://github.com/godwit-email/godwit/compare/v1.30.0...v1.31.0) (2026-11-09)


### Features

* **compose:** complete recipients from contacts ([#564](https://github.com/godwit-email/godwit/issues/564)) ([954bf54](https://github.com/godwit-email/godwit/commit/954bf54a5a92bc9964ba1cddb196b8af38302296))
* import local .eml files into a local archive account ([#560](https://github.com/godwit-email/godwit/issues/560)) ([32d7e5e](https://github.com/godwit-email/godwit/commit/32d7e5e88be682b2a72913d5ded884ff603fba96))
* **labels:** sync labels with IMAP keywords ([#544](https://github.com/godwit-email/godwit/issues/544)) ([b3327bf](https://github.com/godwit-email/godwit/commit/b3327bfcf01f9177e7462b83fb42f227f6b76b57))
* **settings:** one model picker for generate and judge, and OpenRouter's judge models ([#550](https://github.com/godwit-email/godwit/issues/550)) ([32b36e1](https://github.com/godwit-email/godwit/commit/32b36e166147ee0480a696e599015e2ec45ffba3))


### Bug Fixes

* **ai:** list models named by "name" (Liquid decisions API) ([#543](https://github.com/godwit-email/godwit/issues/543)) ([c7e73d3](https://github.com/godwit-email/godwit/commit/c7e73d3e94fee8b33ec3d8dc3d5b85f2c4619155))
* **app:** a lone last plugin card keeps its column's width ([#551](https://github.com/godwit-email/godwit/issues/551)) ([05cac72](https://github.com/godwit-email/godwit/commit/05cac726525fc3fd900b2a3e33162fc6abf0efb0))
* **coretest:** Deliver finishes the account's first sync before its first append ([#568](https://github.com/godwit-email/godwit/issues/568)) ([9b81995](https://github.com/godwit-email/godwit/commit/9b81995d52c0fb7abde7ec8855c23496f1bd5c7a))
* **labels:** auto-label only new mail, not mail a sync backfills ([#570](https://github.com/godwit-email/godwit/issues/570)) ([8166893](https://github.com/godwit-email/godwit/commit/8166893f791db6f7954b5f0f359291acaf02e821)), closes [#567](https://github.com/godwit-email/godwit/issues/567)
* **localarchive:** retry deleting originals Windows briefly holds ([#575](https://github.com/godwit-email/godwit/issues/575)) ([b24d062](https://github.com/godwit-email/godwit/commit/b24d062cc46cf613546a1c138caf111cc687abcc))
* **mail:** date a queued reply no earlier than the message it answers ([#542](https://github.com/godwit-email/godwit/issues/542)) ([8d169b1](https://github.com/godwit-email/godwit/commit/8d169b10fe1d99300e087bff543273da357a8720))

## [1.30.0](https://github.com/godwit-email/godwit/compare/v1.29.0...v1.30.0) (2026-11-08)


### Features

* a body scrolls with the reader, and the compose account picks from a menu ([#537](https://github.com/godwit-email/godwit/issues/537)) ([67c5b78](https://github.com/godwit-email/godwit/commit/67c5b786c9d471144e06eda70429c7688cf87738))
* **extensions:** plugin directory page and install dialog ([#530](https://github.com/godwit-email/godwit/issues/530)) ([587e42d](https://github.com/godwit-email/godwit/commit/587e42ddf1b3628b18f33939305ff1aaa1e4daec))
* **mail:** views, with groups and a default 待处理 ([#531](https://github.com/godwit-email/godwit/issues/531)) ([3aff43e](https://github.com/godwit-email/godwit/commit/3aff43e84da26412f01521b5431ee73bc4ce58e6))
* **plugins:** let the user sign in to a native plugin's service ([#532](https://github.com/godwit-email/godwit/issues/532)) ([b0df396](https://github.com/godwit-email/godwit/commit/b0df3966277515d46cc1b0073352c34e8d3cc424))
* **settings,tray:** add option to hide menu bar icon from settings and context menu ([#515](https://github.com/godwit-email/godwit/issues/515)) ([69c5849](https://github.com/godwit-email/godwit/commit/69c5849cfc787d542a3c1ff60cb58f1b6c227dc9))
* **sync:** Gmail stores one message with several locations ([#526](https://github.com/godwit-email/godwit/issues/526)) ([e6ef8d6](https://github.com/godwit-email/godwit/commit/e6ef8d6760abf59b123d168d6cb042e7f0882b17))


### Bug Fixes

* **app:** keep the log in windows error reports ([#539](https://github.com/godwit-email/godwit/issues/539)) ([185486c](https://github.com/godwit-email/godwit/commit/185486c0a4f9b4ae63d5defadcc404587a4b1d45)), closes [#536](https://github.com/godwit-email/godwit/issues/536)
* **app:** say the server refused the sign-in instead of offering a report ([#540](https://github.com/godwit-email/godwit/issues/540)) ([70fcf8b](https://github.com/godwit-email/godwit/commit/70fcf8b38d1e1b5f4bf90764b2c3c3582fe64457)), closes [#538](https://github.com/godwit-email/godwit/issues/538)
* **plugins:** keep configure as published native plugins expect it ([#535](https://github.com/godwit-email/godwit/issues/535)) ([499ccdc](https://github.com/godwit-email/godwit/commit/499ccdc4a077afbf45c8bc6a17ea156123a4246d))
* **sync:** a move whose COPYUID names a stored copy replaces it ([#514](https://github.com/godwit-email/godwit/issues/514)) ([de0006a](https://github.com/godwit-email/godwit/commit/de0006a27265c993b95bfa08e14b64aa3a15954d))

## [1.29.0](https://github.com/godwit-email/godwit/compare/v1.28.0...v1.29.0) (2026-11-06)


### Features

* **app:** system menus for the reader's sender, security and labels, and the sending account ([#491](https://github.com/godwit-email/godwit/issues/491)) ([4809388](https://github.com/godwit-email/godwit/commit/48093885a2da4bda2d228830e21ea9faaf0c8a4c))
* **auth:** detect hosted corporate mail servers from MX records ([#501](https://github.com/godwit-email/godwit/issues/501)) ([1998f97](https://github.com/godwit-email/godwit/commit/1998f976f9680cacb252888b00aae756331c7d58))
* **auth:** detect servers from the mailservers database ([#502](https://github.com/godwit-email/godwit/issues/502)) ([0959732](https://github.com/godwit-email/godwit/commit/09597328388dcd395389984526efc9ac266b32ba))
* **rules,mail:** add block sender rule action and restore sender block affordances ([#486](https://github.com/godwit-email/godwit/issues/486)) ([da846fa](https://github.com/godwit-email/godwit/commit/da846fa566a784a4ce64e3f299653b4935e2c2a2))
* **rules:** add one level of condition groups ([#511](https://github.com/godwit-email/godwit/issues/511)) ([d27fd43](https://github.com/godwit-email/godwit/commit/d27fd43e6467b04c86a22df999ab28730decb5bb))


### Bug Fixes

* **app:** Delete and forward delete trash the chosen mail ([#496](https://github.com/godwit-email/godwit/issues/496)) ([7ec5c3b](https://github.com/godwit-email/godwit/commit/7ec5c3b3e254d807396463daa1df84a45b57504e)), closes [#494](https://github.com/godwit-email/godwit/issues/494)
* **compose:** a forward stays in the original's conversation ([#495](https://github.com/godwit-email/godwit/issues/495)) ([7ce9ac6](https://github.com/godwit-email/godwit/commit/7ce9ac6bc4e9376e1137b7dcb8230f724571430e))
* **core:** your own sent mail never makes a conversation unread ([#507](https://github.com/godwit-email/godwit/issues/507)) ([5c69825](https://github.com/godwit-email/godwit/commit/5c698257503a7424418103dd81b7310fa7df1d8b))
* **labels:** leave mail in Trash and Junk out of a label's view ([#505](https://github.com/godwit-email/godwit/issues/505)) ([2517389](https://github.com/godwit-email/godwit/commit/25173892216df47f75ba9fd2a52b6e50a3a11835))
* **rules,i18n:** size condition logic pill to its word and uppercase labels ([#513](https://github.com/godwit-email/godwit/issues/513)) ([d66189a](https://github.com/godwit-email/godwit/commit/d66189a0e0282bec0e15b8772ab1496e9bdf8b87))
* **sync,i18n:** guard empty folder LIST and fix Korean filter chip ([#508](https://github.com/godwit-email/godwit/issues/508)) ([48b1c21](https://github.com/godwit-email/godwit/commit/48b1c21776c4108d7d8080a6b1df710fba2dd54e))


### Performance Improvements

* **core:** download a message's inline images over one connection ([#487](https://github.com/godwit-email/godwit/issues/487)) ([f8234f5](https://github.com/godwit-email/godwit/commit/f8234f5a4cd7f74ede4e60e0407484d6674d47c7))
* **reader:** show a message's body before its inline images download ([#510](https://github.com/godwit-email/godwit/issues/510)) ([d331abb](https://github.com/godwit-email/godwit/commit/d331abb217b5d3ca26a5af14dfd54fd15a9b8501))

## [1.28.0](https://github.com/godwit-email/godwit/compare/v1.27.0...v1.28.0) (2026-11-05)


### Features

* **app:** icons in a mail row's menu, and subtitles in the tray's recent codes ([#488](https://github.com/godwit-email/godwit/issues/488)) ([b62ce3a](https://github.com/godwit-email/godwit/commit/b62ce3a5dab22b18c7b5450ee8ab1ee0edbd1e80))
* **app:** show sender avatars in the tray's recent sign-in codes ([#483](https://github.com/godwit-email/godwit/issues/483)) ([f6848a9](https://github.com/godwit-email/godwit/commit/f6848a94e12ce41e7748d3631f9e1e51d2560374))


### Bug Fixes

* **wit:** show the mail a question quoted ([#482](https://github.com/godwit-email/godwit/issues/482)) ([5afb9cc](https://github.com/godwit-email/godwit/commit/5afb9ccb4d5ca41753460352b733860c9ca6d2d8))

## [1.27.0](https://github.com/godwit-email/godwit/compare/v1.26.2...v1.27.0) (2026-11-05)


### Features

* **app:** show a conversation's message count in its list row ([#477](https://github.com/godwit-email/godwit/issues/477)) ([d9ec4f4](https://github.com/godwit-email/godwit/commit/d9ec4f4ec8d3e295c3279aedd5c63e91e7730d2e))


### Bug Fixes

* **app:** open the bug report form from the report link, and add issue forms ([#474](https://github.com/godwit-email/godwit/issues/474)) ([4d91220](https://github.com/godwit-email/godwit/commit/4d9122007665bad5dcf96da47d04b1ef79615cd0))
* **mail:** a reply to your own mail goes to its recipients ([#476](https://github.com/godwit-email/godwit/issues/476)) ([492893b](https://github.com/godwit-email/godwit/commit/492893b3fc07b2671dd08b55a2462b3242bbc057))
* **ui:** preserve disabled button styles with updated MyGo ([#478](https://github.com/godwit-email/godwit/issues/478)) ([2b9999f](https://github.com/godwit-email/godwit/commit/2b9999f1fcc8bd4a2b382a9873896cf9c5f880b4))

## [1.26.2](https://github.com/godwit-email/godwit/compare/v1.26.1...v1.26.2) (2026-11-04)


### Bug Fixes

* **mail:** recover messages with invalid UTF-8 headers ([#470](https://github.com/godwit-email/godwit/issues/470)) ([4c47412](https://github.com/godwit-email/godwit/commit/4c474129c4dd95e6cda53d10f97bea0d0ae00cb6))
* **mail:** replace non-UTF-8 bytes in attachment metadata ([#469](https://github.com/godwit-email/godwit/issues/469)) ([69fdb94](https://github.com/godwit-email/godwit/commit/69fdb9476aae693ad69134f482f156731e24b2cb)), closes [#467](https://github.com/godwit-email/godwit/issues/467)

## [1.26.1](https://github.com/godwit-email/godwit/compare/v1.26.0...v1.26.1) (2026-11-04)


### Bug Fixes

* **imap:** accept Alibaba Mail's cut-down HEADER.FIELDS echo ([#463](https://github.com/godwit-email/godwit/issues/463)) ([7d1d081](https://github.com/godwit-email/godwit/commit/7d1d081ab6c8fc3137173c28985d555684d1ee91)), closes [#458](https://github.com/godwit-email/godwit/issues/458)
* **mail:** show a Gmail message once across INBOX, labels and All Mail ([#464](https://github.com/godwit-email/godwit/issues/464)) ([d8b8c98](https://github.com/godwit-email/godwit/commit/d8b8c988beb42f9540fd7dc22dc3f3511f3fd084)), closes [#454](https://github.com/godwit-email/godwit/issues/454)
* **sync:** pace rounds when the server keeps ending IDLE at once ([#465](https://github.com/godwit-email/godwit/issues/465)) ([1f8a1ad](https://github.com/godwit-email/godwit/commit/1f8a1ad60548db5ee2fb89cd1de44637e3a184fb)), closes [#453](https://github.com/godwit-email/godwit/issues/453)

## [1.26.0](https://github.com/godwit-email/godwit/compare/v1.25.0...v1.26.0) (2026-11-04)


### Features

* **mail:** allow editing labels and security classifications per email ([#435](https://github.com/godwit-email/godwit/issues/435)) ([ceb5917](https://github.com/godwit-email/godwit/commit/ceb5917173a5ae7596a444773956be30b7d87c84))
* **mail:** hide purged mail optimistically and provide undo action ([#449](https://github.com/godwit-email/godwit/issues/449)) ([ea1a1a5](https://github.com/godwit-email/godwit/commit/ea1a1a5a074e7ac410267035db599f8ea30f524e))
* **rules:** mail rules ([#448](https://github.com/godwit-email/godwit/issues/448)) ([f770df7](https://github.com/godwit-email/godwit/commit/f770df78c904328f3286ad7bd2ba32603acafa9d))
* **settings:** install Godwit into Claude as an extension, and connect Antigravity and Grok ([#437](https://github.com/godwit-email/godwit/issues/437)) ([c1a5722](https://github.com/godwit-email/godwit/commit/c1a572210d805f6b07a6eb74d42f8dd59ff785c8))
* **shell:** offer a newer version in a card above Settings ([#452](https://github.com/godwit-email/godwit/issues/452)) ([23069de](https://github.com/godwit-email/godwit/commit/23069de625c58e8a4af6f71ec3d2a634984ec3bc))
* **sync:** put the masked IMAP traffic before a parse error in the error report ([#451](https://github.com/godwit-email/godwit/issues/451)) ([f23aa6d](https://github.com/godwit-email/godwit/commit/f23aa6dfe20f5f71e38c2a43ba5e506197609456)), closes [#450](https://github.com/godwit-email/godwit/issues/450)


### Bug Fixes

* **mail:** decode a quoted-printable part that carries a NUL ([#457](https://github.com/godwit-email/godwit/issues/457)) ([25d74bf](https://github.com/godwit-email/godwit/commit/25d74bf48752cae2ec5527e4764ed6d0fc51425b))
* **rpcbind:** audit full calls that make a rule forward mail ([#462](https://github.com/godwit-email/godwit/issues/462)) ([c3e0fc9](https://github.com/godwit-email/godwit/commit/c3e0fc9b5ae28caad39415dd8ba10083ee608d40))

## [1.25.0](https://github.com/godwit-email/godwit/compare/v1.24.1...v1.25.0) (2026-11-02)


### Features

* **conn:** dial IMAP and SMTP through the system proxy ([#422](https://github.com/godwit-email/godwit/issues/422)) ([ca7c025](https://github.com/godwit-email/godwit/commit/ca7c0257d9ff8a7df5d1e582d9cb26e7e1ed70df))
* **settings:** a Godwit proxy setting — follow the system, custom, or off ([#432](https://github.com/godwit-email/godwit/issues/432)) ([759c106](https://github.com/godwit-email/godwit/commit/759c1066d7bb46a0ccea18f179d5fac55c91b496))


### Bug Fixes

* **windows:** open the window on a tray click, and run gh without a console ([#423](https://github.com/godwit-email/godwit/issues/423)) ([019c9f8](https://github.com/godwit-email/godwit/commit/019c9f876ed6ba16aef33be6f14ea244e2573205))

## [1.24.1](https://github.com/godwit-email/godwit/compare/v1.24.0...v1.24.1) (2026-11-01)


### Bug Fixes

* **conn:** sign in to SMTP with AUTH LOGIN when PLAIN isn't offered ([#414](https://github.com/godwit-email/godwit/issues/414)) ([63dab24](https://github.com/godwit-email/godwit/commit/63dab241d5ab8e6bf3d01904250317c5721033f2)), closes [#406](https://github.com/godwit-email/godwit/issues/406)

## [1.24.0](https://github.com/godwit-email/godwit/compare/v1.23.1...v1.24.0) (2026-11-01)


### Features

* **app:** report an unknown error as a GitHub issue ([#409](https://github.com/godwit-email/godwit/issues/409)) ([198a137](https://github.com/godwit-email/godwit/commit/198a137eccad0203c196d6e0d9d43946a22c89fd))

## [1.23.1](https://github.com/godwit-email/godwit/compare/v1.23.0...v1.23.1) (2026-11-01)


### Bug Fixes

* **conn:** retry with STARTTLS when an SSL/TLS port greets in plaintext ([#407](https://github.com/godwit-email/godwit/issues/407)) ([698952e](https://github.com/godwit-email/godwit/commit/698952ee3ff5060cdaedb195977d6fa09d401787)), closes [#406](https://github.com/godwit-email/godwit/issues/406)

## [1.23.0](https://github.com/godwit-email/godwit/compare/v1.22.0...v1.23.0) (2026-11-01)


### Features

* **reader:** show the system's file type icon on attachment tiles ([#405](https://github.com/godwit-email/godwit/issues/405)) ([4d774a6](https://github.com/godwit-email/godwit/commit/4d774a65ebe46ceaacc08c65ad0e72c23e657f69))


### Bug Fixes

* **assist:** one-click and selection rewrites follow the sending account ([#400](https://github.com/godwit-email/godwit/issues/400)) ([b27392e](https://github.com/godwit-email/godwit/commit/b27392e12618f2875f887f484d5c8127d0c0e612))
* **reader:** bare links in AI output end at CJK punctuation ([#403](https://github.com/godwit-email/godwit/issues/403)) ([1fede1a](https://github.com/godwit-email/godwit/commit/1fede1a03f232b9907fdbe02d11ccfa029a8457e))

## [1.22.0](https://github.com/godwit-email/godwit/compare/v1.21.0...v1.22.0) (2026-11-01)


### Features

* **ai:** answer judge questions with the small model when no judge is set ([#380](https://github.com/godwit-email/godwit/issues/380)) ([8fbdf20](https://github.com/godwit-email/godwit/commit/8fbdf20c0a410de65a428cf3f813aecc52f33259))
* **ai:** give quick replies the whole thread ([#382](https://github.com/godwit-email/godwit/issues/382)) ([6536505](https://github.com/godwit-email/godwit/commit/65365051ce39a631dbc87014d10c213b4b8897e6))
* **auth:** sign in to Gmail with OAuth (own client, client_secret import, Thunderbird's public client) ([#395](https://github.com/godwit-email/godwit/issues/395)) ([72d3462](https://github.com/godwit-email/godwit/commit/72d3462d18d25b10a77e490300a16eef98ade156))
* **contacts:** contacts page beside Mail and Wit, with unsubscribe, undoable archive all and block ([#383](https://github.com/godwit-email/godwit/issues/383)) ([f2a02ab](https://github.com/godwit-email/godwit/commit/f2a02ab47ed0e3caca280c4c92bdfc55d25f14ca))
* **windows:** check for updates in the Microsoft Store version ([#378](https://github.com/godwit-email/godwit/issues/378)) ([67eeeb9](https://github.com/godwit-email/godwit/commit/67eeeb98a9966f4e0ba590fa0bd3ab8913684c02))


### Bug Fixes

* **ai:** name the destination on Wit's unsubscribe and open-link approvals ([#384](https://github.com/godwit-email/godwit/issues/384)) ([05f537c](https://github.com/godwit-email/godwit/commit/05f537c1533a8a08815279262125199951783f92))
* **imap:** work around Tencent Exmail's BODYSTRUCTURE and HEADER.FIELDS quirks ([#394](https://github.com/godwit-email/godwit/issues/394)) ([66e7967](https://github.com/godwit-email/godwit/commit/66e7967602e792011d0f7a89a6d83146ef762062)), closes [#387](https://github.com/godwit-email/godwit/issues/387) [#388](https://github.com/godwit-email/godwit/issues/388)
* **sync:** import Gmail messages whose BODYSTRUCTURE go-imap rejects ([#396](https://github.com/godwit-email/godwit/issues/396)) ([d53c836](https://github.com/godwit-email/godwit/commit/d53c836793d03cef43a1e41d9caa7a98e8bfb10f))

## [1.21.0](https://github.com/godwit-email/godwit/compare/v1.20.2...v1.21.0) (2026-10-30)


### Features

* **ai,reader:** responsive single-line quick replies with universal intent extraction ([#373](https://github.com/godwit-email/godwit/issues/373)) ([dc8bd91](https://github.com/godwit-email/godwit/commit/dc8bd91ad871b37c998839f273e09adb24aa9a3c))
* **mail:** add folder bulk actions for empty trash, empty spam, and mark all as read ([#377](https://github.com/godwit-email/godwit/issues/377)) ([f7cb1a0](https://github.com/godwit-email/godwit/commit/f7cb1a0d7f684acf6e7ac62a99c0da645ea1a76d))
* **mail:** add per-account labels collapsible group to sidebar ([#360](https://github.com/godwit-email/godwit/issues/360)) ([d4d01f9](https://github.com/godwit-email/godwit/commit/d4d01f9814a4f8145d51a7d47579abae1c9fd60f))
* **mask:** recognition model for masking (ADR 0028, [#363](https://github.com/godwit-email/godwit/issues/363)) ([#371](https://github.com/godwit-email/godwit/issues/371)) ([667b040](https://github.com/godwit-email/godwit/commit/667b0400b3b6df7a3492f0af54c7b2f665be2f82))
* **palette:** add filter menu icons, fill styles, and hide floating preview ([#362](https://github.com/godwit-email/godwit/issues/362)) ([939b12b](https://github.com/godwit-email/godwit/commit/939b12b2d540b5d157b75236e4c88d863ae50905))
* **reader:** display account sidebar name instead of generic 'me' in message recipients ([#375](https://github.com/godwit-email/godwit/issues/375)) ([3b094c0](https://github.com/godwit-email/godwit/commit/3b094c0ac99fea09e793d6b36c35e913241199fc))
* **security:** add display-name spoofing protection, verification badges, and AI fraud classification ([#359](https://github.com/godwit-email/godwit/issues/359)) ([4b699a7](https://github.com/godwit-email/godwit/commit/4b699a76ddde92c02bd06cd4fb47afe73595df96))


### Bug Fixes

* **wit:** give the prompt input a soft shadow that deepens on focus ([#376](https://github.com/godwit-email/godwit/issues/376)) ([f79d7eb](https://github.com/godwit-email/godwit/commit/f79d7ebe186939aa907bf11d991cae19ecdd73a1))

## [1.20.2](https://github.com/godwit-email/godwit/compare/v1.20.1...v1.20.2) (2026-10-30)


### Bug Fixes

* **kit:** glass popovers stand a web view's screenshot in for it ([#361](https://github.com/godwit-email/godwit/issues/361)) ([d69396f](https://github.com/godwit-email/godwit/commit/d69396f00346c4bec0414e687ce942d2f2b401f7))

## [1.20.1](https://github.com/godwit-email/godwit/compare/v1.20.0...v1.20.1) (2026-10-30)


### Bug Fixes

* close audit findings in sending, sync, storage, attachments, Wit and plugins ([#352](https://github.com/godwit-email/godwit/issues/352)) ([58a7d62](https://github.com/godwit-email/godwit/commit/58a7d622494a71312c391b53fdbf7426f9a69baf))
* **mailsync:** read envelope fields from headers, not ENVELOPE ([#358](https://github.com/godwit-email/godwit/issues/358)) ([0c03b24](https://github.com/godwit-email/godwit/commit/0c03b24cccea5748c7e36254630b384fdaf6dd95))

## [1.20.0](https://github.com/godwit-email/godwit/compare/v1.19.0...v1.20.0) (2026-10-29)


### Features

* **avatar:** show BIMI logos published by DMARC-enforcing sender domains ([#351](https://github.com/godwit-email/godwit/issues/351)) ([feea547](https://github.com/godwit-email/godwit/commit/feea5476ec23aff8a138694d4abc284dbb140cb4))
* **wit:** load sender avatars on cited mail cards ([#348](https://github.com/godwit-email/godwit/issues/348)) ([136cc01](https://github.com/godwit-email/godwit/commit/136cc01e378cdb59f3ad5f85ee2e708574d94e5f))


### Bug Fixes

* follow mygo 0.7's installer names in download links, the cask and pruning ([#349](https://github.com/godwit-email/godwit/issues/349)) ([d40f800](https://github.com/godwit-email/godwit/commit/d40f8009cb2b8565f9fed489a22ebb7df4cc0478))

## [1.19.0](https://github.com/godwit-email/godwit/compare/v1.18.0...v1.19.0) (2026-10-29)


### Features

* **app:** reader redesign — one sheet, folded gists, thread digest ([#342](https://github.com/godwit-email/godwit/issues/342)) ([5c0684c](https://github.com/godwit-email/godwit/commit/5c0684c6588688a365cf63b4dc4726ee36cdcc8d))
* count tracking pixels apart from remote images ([#333](https://github.com/godwit-email/godwit/issues/333)) ([40848a0](https://github.com/godwit-email/godwit/commit/40848a05d437d7ec399f6fd85167bc17970fba8b))
* **kit,web:** frosted liquid glass for popovers, overlays, and controls ([#331](https://github.com/godwit-email/godwit/issues/331)) ([4eee858](https://github.com/godwit-email/godwit/commit/4eee8580763047d78f0b3e12059742c8a4f9c911))
* **mail:** add reply, reply all, and forward actions to row context menu ([#343](https://github.com/godwit-email/godwit/issues/343)) ([3dc4a88](https://github.com/godwit-email/godwit/commit/3dc4a88608e5707c66038fbe5db29c79d2f232f5))
* **settings:** give every setting one owner; 智能 page with one-click Claude and Codex; masking log by request ([#347](https://github.com/godwit-email/godwit/issues/347)) ([442791b](https://github.com/godwit-email/godwit/commit/442791bc0acdbd78c6eb9b2c0a8882588c620248))
* **wit:** add frosted glass info tooltip and ICU pluralization to masking note ([#346](https://github.com/godwit-email/godwit/issues/346)) ([90ee371](https://github.com/godwit-email/godwit/commit/90ee371070a94d539fc17dbbb2e87d0301deaa8f))
* **wit:** add humanize skill to remove AI writing patterns from drafts ([#344](https://github.com/godwit-email/godwit/issues/344)) ([fc8ebd5](https://github.com/godwit-email/godwit/commit/fc8ebd53282c16fd8e1517c6180398b724832fbc))


### Bug Fixes

* **assist:** convert plain text drafts into HTML paragraphs and line breaks ([#345](https://github.com/godwit-email/godwit/issues/345)) ([9b1eebc](https://github.com/godwit-email/godwit/commit/9b1eebce61ac46dd4ccd6a323365cbe2a22c81ca))

## [1.18.0](https://github.com/godwit-email/godwit/compare/v1.17.0...v1.18.0) (2026-10-28)


### Features

* ⌘K search palette for mail, conversations, contacts and attachments ([#326](https://github.com/godwit-email/godwit/issues/326)) ([a023381](https://github.com/godwit-email/godwit/commit/a023381b1946a955f2023564714e32a4d99bbe60))
* **app:** unframe the reader toolbar; save and print move to a more menu ([#332](https://github.com/godwit-email/godwit/issues/332)) ([1b2d0cf](https://github.com/godwit-email/godwit/commit/1b2d0cf4f4072c893e11541514a2bc0dc2a542af))
* **kit:** harmonize sidebar item hover and selected states ([#330](https://github.com/godwit-email/godwit/issues/330)) ([8583948](https://github.com/godwit-email/godwit/commit/8583948c9dd0cb604726216e83691606eb84219b))
* **kit:** soften list row hover contrast scoped to kit.List ([#329](https://github.com/godwit-email/godwit/issues/329)) ([7306196](https://github.com/godwit-email/godwit/commit/7306196db92e447d9a56141cbd0d5c7c72f10b6e))
* mask text sent to cloud services (ADR 0025) ([#309](https://github.com/godwit-email/godwit/issues/309)) ([e798cea](https://github.com/godwit-email/godwit/commit/e798cea81132c7c7ad0b2831e71972501b1f06f2))

## [1.17.0](https://github.com/godwit-email/godwit/compare/v1.16.0...v1.17.0) (2026-10-27)


### Features

* **i18n:** localize date and time formatting according to Unicode CLDR standards ([#306](https://github.com/godwit-email/godwit/issues/306)) ([3adf210](https://github.com/godwit-email/godwit/commit/3adf2103a37e81521c450bd61b9beef1a6f1a9c3))
* **mail:** direct star toggle on mail rows and per-account starred category ([#291](https://github.com/godwit-email/godwit/issues/291)) ([065c017](https://github.com/godwit-email/godwit/commit/065c017ce719880aa15f4b8f6d4e8040e29f65ff))
* **mail:** enable context menu transitions across inbox, archive, junk, and trash ([#304](https://github.com/godwit-email/godwit/issues/304)) ([84eb57d](https://github.com/godwit-email/godwit/commit/84eb57ddc004d85a04cd48b108a3c3d2c451e7ad))
* **reader,settings:** sender actions popover and blocked senders management ([#292](https://github.com/godwit-email/godwit/issues/292)) ([05417f9](https://github.com/godwit-email/godwit/commit/05417f98583549653679b73198f2a01f7c20bf58))
* **reader:** adapt email colors to their backgrounds in dark mode ([#301](https://github.com/godwit-email/godwit/issues/301)) ([9b5ac8a](https://github.com/godwit-email/godwit/commit/9b5ac8a41780c3b7369fb11d07239e1146e53cb5))
* **reader:** add save mail (CMD+S) and print mail (CMD+P) actions ([#305](https://github.com/godwit-email/godwit/issues/305)) ([000f819](https://github.com/godwit-email/godwit/commit/000f8196d145f242636ccc9b9041fed74bf6658c))
* **shell,sync:** polish sync status popover layout, account icons, and alignment ([#285](https://github.com/godwit-email/godwit/issues/285)) ([964ea28](https://github.com/godwit-email/godwit/commit/964ea289f2a6ab2bda6901054a0553e3c75cedfe))
* **wit:** add mail triage, flag & reply actions with interactive batch approval card ([#302](https://github.com/godwit-email/godwit/issues/302)) ([ff0e5f7](https://github.com/godwit-email/godwit/commit/ff0e5f78af3608bbeb5e980edb0d5d873816b9fa))
* **wit:** cache a conversation's prompt and show its cache hits ([#283](https://github.com/godwit-email/godwit/issues/283)) ([526d69f](https://github.com/godwit-email/godwit/commit/526d69f30e6f557bc09998df647fbf3d36cd81ab))


### Bug Fixes

* **app:** deflake TestPageMailtoFromDefaultAccount ([#308](https://github.com/godwit-email/godwit/issues/308)) ([9e0e9c1](https://github.com/godwit-email/godwit/commit/9e0e9c1ab15b2d9fb1f005954c4c643dda7fd542))
* **mail:** leave Junk and Trash out of an account's unread count ([#303](https://github.com/godwit-email/godwit/issues/303)) ([816bb6f](https://github.com/godwit-email/godwit/commit/816bb6f18e0920145cd202c66dde363006c2295a))
* **reader:** match native webview background for transparent body ([#294](https://github.com/godwit-email/godwit/issues/294)) ([96ca375](https://github.com/godwit-email/godwit/commit/96ca37539ba6e3ca751ca15e10ba53bc1d7c0bdf))
* **wit:** add explicit close button to quote search popover ([#286](https://github.com/godwit-email/godwit/issues/286)) ([4931286](https://github.com/godwit-email/godwit/commit/49312865ab38e1759bdd87aab97513084f864701))
* **wit:** give the time note in the UI's current time zone ([#307](https://github.com/godwit-email/godwit/issues/307)) ([cbb4193](https://github.com/godwit-email/godwit/commit/cbb4193aa50a3d6cfc3b4435da385b5c9f8bd9bd)), closes [#146](https://github.com/godwit-email/godwit/issues/146)

## [1.16.0](https://github.com/godwit-email/godwit/compare/v1.15.0...v1.16.0) (2026-10-26)


### Features

* **account,wit:** per-account AI instructions for drafting ([#269](https://github.com/godwit-email/godwit/issues/269)) ([d2f87b7](https://github.com/godwit-email/godwit/commit/d2f87b7422ef83cddcc17bc702d11d310edd43af))
* **compose,wit:** draft review cards, settled-edit status and no-op edits (slim redo of [#268](https://github.com/godwit-email/godwit/issues/268)) ([#276](https://github.com/godwit-email/godwit/issues/276)) ([3871608](https://github.com/godwit-email/godwit/commit/387160826e98050f8bbd2169d12386b783d26fad))
* **compose:** toolbar undo and redo over the editor's own history ([#279](https://github.com/godwit-email/godwit/issues/279)) ([498e496](https://github.com/godwit-email/godwit/commit/498e4963ba92655f1acf07e341a3d0c561cafdc0))
* **models:** on-demand service tests, compose model persistence, and Apple Intelligence service row ([#272](https://github.com/godwit-email/godwit/issues/272)) ([1eeb205](https://github.com/godwit-email/godwit/commit/1eeb20517a3a6e00f40fd276c3f7c2ffd10afbc5))
* **reader,settings:** collapse long thread history into expandable card with configurable threshold ([#273](https://github.com/godwit-email/godwit/issues/273)) ([904eb3f](https://github.com/godwit-email/godwit/commit/904eb3f7d1147c21d3c9eaaff94a7a3a7b4a7e5f))
* **settings,labels:** add label display style setting (icon and text, icon only, text only) ([#275](https://github.com/godwit-email/godwit/issues/275)) ([ab50787](https://github.com/godwit-email/godwit/commit/ab5078740da17fc79d8f27139ff780cedeb59f28))
* **settings:** Wit instructions, bordered cards, sidebar names, signature editor ([#282](https://github.com/godwit-email/godwit/issues/282)) ([e04ade8](https://github.com/godwit-email/godwit/commit/e04ade8e127bc710789384f81f89d84c6d2cff17))
* **wit:** show an answer's steps in the order they came ([#252](https://github.com/godwit-email/godwit/issues/252)) ([d5eccc8](https://github.com/godwit-email/godwit/commit/d5eccc86cac267a6712f21fbe568486da1d61986))


### Bug Fixes

* **mail,reader:** preserve multi-line inline styles and prevent dark canvas inversion in dark mode ([#274](https://github.com/godwit-email/godwit/issues/274)) ([97de648](https://github.com/godwit-email/godwit/commit/97de6482c9e0d94ce10b38009323999589ea8e29))
* **mail:** keep a table's cellspacing, cellpadding and border ([#281](https://github.com/godwit-email/godwit/issues/281)) ([54f17f4](https://github.com/godwit-email/godwit/commit/54f17f4dcc03f7489b0807d60aba7851d60db122))
* **reader,images:** load remote images behind fake-ip TUN proxies and the macOS system proxy ([#280](https://github.com/godwit-email/godwit/issues/280)) ([7ffc718](https://github.com/godwit-email/godwit/commit/7ffc718d76bd9ce1d7f2fda9f966d88329f3d4b3))
* **shell,theme:** eliminate white flash on startup in light and dark mode ([#278](https://github.com/godwit-email/godwit/issues/278)) ([af946b2](https://github.com/godwit-email/godwit/commit/af946b20841132882561ae9af847cd7a659c96b8))
* **sync:** eliminate redundant sync rounds and stabilize multi-account sync status ([#271](https://github.com/godwit-email/godwit/issues/271)) ([7ea4c56](https://github.com/godwit-email/godwit/commit/7ea4c56e046d0796f547380e0d62954e18215da6))

## [1.15.0](https://github.com/godwit-email/godwit/compare/v1.14.0...v1.15.0) (2026-10-25)


### Features

* **ai:** delete Genkit; pi is the only agent runtime ([#236](https://github.com/godwit-email/godwit/issues/236)) ([#250](https://github.com/godwit-email/godwit/issues/250)) ([e96e322](https://github.com/godwit-email/godwit/commit/e96e322127bb51815d470a940fe1d9ee97f65114))
* **ai:** interrupt and resume approvals and questions on pi ([#233](https://github.com/godwit-email/godwit/issues/233)) ([#247](https://github.com/godwit-email/godwit/issues/247)) ([9ce3ada](https://github.com/godwit-email/godwit/commit/9ce3ada2646d47d551f7bf34d4c3aabb880525f8))
* **ai:** run new Wit conversations on pi-agent-core with read-only tools ([#232](https://github.com/godwit-email/godwit/issues/232)) ([#244](https://github.com/godwit-email/godwit/issues/244)) ([77dc804](https://github.com/godwit-email/godwit/commit/77dc804254aac289ff2e7241799e2483dc324775))
* **ai:** run one-off generation on pi for every model service kind ([#230](https://github.com/godwit-email/godwit/issues/230)) ([#242](https://github.com/godwit-email/godwit/issues/242)) ([7490bb4](https://github.com/godwit-email/godwit/commit/7490bb4e81464bf6376ad94cca42fadebd2358e6))
* **ai:** run plugin models and judges on pi behind the Labs switch ([#231](https://github.com/godwit-email/godwit/issues/231)) ([#245](https://github.com/godwit-email/godwit/issues/245)) ([cda9097](https://github.com/godwit-email/godwit/commit/cda9097d167ce5d1b879e1be7ef6bc1c5eca02b4))
* **ai:** run the compose window's Assist on pi behind the Labs switch ([#235](https://github.com/godwit-email/godwit/issues/235)) ([#249](https://github.com/godwit-email/godwit/issues/249)) ([dd81a59](https://github.com/godwit-email/godwit/commit/dd81a597ebac037635af86cc732f8fe707bc49aa))
* **ai:** run the mail summary on pi + moejs behind a Labs switch ([#229](https://github.com/godwit-email/godwit/issues/229)) ([#240](https://github.com/godwit-email/godwit/issues/240)) ([347cbcb](https://github.com/godwit-email/godwit/commit/347cbcb0fad62ee9fecae58d978f16d593cce89e))
* **ai:** save every conversation as pi messages and convert old ones at startup ([#234](https://github.com/godwit-email/godwit/issues/234)) ([#246](https://github.com/godwit-email/godwit/issues/246)) ([a61f7b3](https://github.com/godwit-email/godwit/commit/a61f7b3ea060bee00d7b60889ffc4d4bedba7f0f))
* **plugins:** run every script plugin on moejs and delete goja ([#248](https://github.com/godwit-email/godwit/issues/248)) ([ea2cc67](https://github.com/godwit-email/godwit/commit/ea2cc67acbd617ec10b0db6462f9d42ac50c05ab))
* **plugins:** run translate script plugins on moejs behind the Labs switch ([#237](https://github.com/godwit-email/godwit/issues/237)) ([#243](https://github.com/godwit-email/godwit/issues/243)) ([ec39319](https://github.com/godwit-email/godwit/commit/ec39319cb85ee6490d32b775e436fb16e9e2458f))

## [1.14.0](https://github.com/godwit-email/godwit/compare/v1.13.0...v1.14.0) (2026-10-24)


### Features

* **ai:** drop AI cache outputs unused for 30 days ([#222](https://github.com/godwit-email/godwit/issues/222)) ([6b6c13d](https://github.com/godwit-email/godwit/commit/6b6c13d44f4b4c403a8da37e12bf719565923678))
* **outbox:** undo send, retry by SMTP reply, hand back mail queued too long ([#227](https://github.com/godwit-email/godwit/issues/227)) ([0a5e26d](https://github.com/godwit-email/godwit/commit/0a5e26de5c875675d6614ced422fc190d431d6e1))
* **reader:** one-click unsubscribe by RFC 8058 headers only ([#225](https://github.com/godwit-email/godwit/issues/225)) ([ef5cce9](https://github.com/godwit-email/godwit/commit/ef5cce972d405bd36ca0a8924b8d1f8784a9056d))


### Bug Fixes

* **wit:** answer at the tool-call limit; summaries of mail are data ([#223](https://github.com/godwit-email/godwit/issues/223)) ([cafda00](https://github.com/godwit-email/godwit/commit/cafda00d1cf84f37683bdaac7f62fafa5a4efa43))

## [1.13.0](https://github.com/godwit-email/godwit/compare/v1.12.1...v1.13.0) (2026-10-24)


### Features

* **mcp:** MCP Apps show tools and sending through godwit mcp ([#200](https://github.com/godwit-email/godwit/issues/200)) ([7b901c1](https://github.com/godwit-email/godwit/commit/7b901c10e11a44fb5003df2070eb6a2892ba1489))
* **settings:** redesign the About page around the 3D bird ([#195](https://github.com/godwit-email/godwit/issues/195)) ([843840c](https://github.com/godwit-email/godwit/commit/843840ce1a8d7f221e526adb83fc3139b34634fb))
* **wit:** ask_user_question lets the model ask the user in an Ask run ([#203](https://github.com/godwit-email/godwit/issues/203)) ([599a4a6](https://github.com/godwit-email/godwit/commit/599a4a658235d5fc6d874f41ce1e4dfdc64e2caa))


### Bug Fixes

* **ai:** give models only the mail text the reader shows ([#209](https://github.com/godwit-email/godwit/issues/209)) ([0366ce4](https://github.com/godwit-email/godwit/commit/0366ce44275f0c99cd7fccfbc85769c19eabef9e))
* **ai:** let a nil *Error format without a nil dereference ([#205](https://github.com/godwit-email/godwit/issues/205)) ([5ef1756](https://github.com/godwit-email/godwit/commit/5ef175618b4cb9e62e3870ade18b26e72669e279))

## [1.12.1](https://github.com/godwit-email/godwit/compare/v1.12.0...v1.12.1) (2026-10-24)


### Bug Fixes

* **wit:** a resumed run sends the summary its first request sent ([#188](https://github.com/godwit-email/godwit/issues/188)) ([7065974](https://github.com/godwit-email/godwit/commit/7065974c471634542ab82bdf3b3797796faa98aa)), closes [#176](https://github.com/godwit-email/godwit/issues/176)
* **wit:** cancel a draft's runs before deleting or sending it ([#193](https://github.com/godwit-email/godwit/issues/193)) ([389d4c7](https://github.com/godwit-email/godwit/commit/389d4c78bf91cf0bf50485e9700974dd9ac85db9)), closes [#178](https://github.com/godwit-email/godwit/issues/178)
* **wit:** close the open calls a failed run leaves before the next question ([#191](https://github.com/godwit-email/godwit/issues/191)) ([3ee6a39](https://github.com/godwit-email/godwit/commit/3ee6a3972cda891084552fa0816966a1de69dda8))
* **wit:** compact a conversation one stretch at a time within the model's budget ([#186](https://github.com/godwit-email/godwit/issues/186)) ([1dfdec8](https://github.com/godwit-email/godwit/commit/1dfdec8352aec416d497b425a72b60fac1a61f0c)), closes [#173](https://github.com/godwit-email/godwit/issues/173)
* **wit:** drop the conversation a ⌘K rewrite made when its run fails to start ([#189](https://github.com/godwit-email/godwit/issues/189)) ([1f5690b](https://github.com/godwit-email/godwit/commit/1f5690bd4885478343eec4b68743ac02f8bc4ac8)), closes [#179](https://github.com/godwit-email/godwit/issues/179)
* **wit:** keep large integers in tool calls and results exact across runs ([#185](https://github.com/godwit-email/godwit/issues/185)) ([8153c91](https://github.com/godwit-email/godwit/commit/8153c91c1d63f6af4588be02d099c2a3b11c8835)), closes [#172](https://github.com/godwit-email/godwit/issues/172)
* **wit:** keep the last two turns whole when a kept summary reaches into them ([#183](https://github.com/godwit-email/godwit/issues/183)) ([61ca57e](https://github.com/godwit-email/godwit/commit/61ca57e1ab4e1a5f59132e10599199165aa19f4b)), closes [#170](https://github.com/godwit-email/godwit/issues/170)
* **wit:** read a compaction's history after its summary epoch ([#190](https://github.com/godwit-email/godwit/issues/190)) ([c0137e0](https://github.com/godwit-email/godwit/commit/c0137e043968dc8e4e3b2f376223c6eee6d56160)), closes [#175](https://github.com/godwit-email/godwit/issues/175)
* **wit:** use the summary when asking again right after its end ([#184](https://github.com/godwit-email/godwit/issues/184)) ([3d4b5ba](https://github.com/godwit-email/godwit/commit/3d4b5ba648489072f0a42de6a4be1b675f81fcaa)), closes [#171](https://github.com/godwit-email/godwit/issues/171)

## [1.12.0](https://github.com/godwit-email/godwit/compare/v1.11.0...v1.12.0) (2026-10-23)


### Features

* redraw the godwit logo and fly an origami godwit through the site hero ([#181](https://github.com/godwit-email/godwit/issues/181)) ([641516b](https://github.com/godwit-email/godwit/commit/641516bce9d9a1cd65855a6801e0dc3d6f0a2d28))
* **settings:** draw sections as borderless filled blocks ([#169](https://github.com/godwit-email/godwit/issues/169)) ([8bf8612](https://github.com/godwit-email/godwit/commit/8bf86122461635510057ebaa544ef156cccd826d))
* **wit:** say how long an answer worked on its steps line ([#166](https://github.com/godwit-email/godwit/issues/166)) ([8dccf25](https://github.com/godwit-email/godwit/commit/8dccf25071f25cc1f2569ed5d5e4b5d11ec235fc))


### Bug Fixes

* **reader:** stop table columns in HTML mail shrinking to one letter ([#168](https://github.com/godwit-email/godwit/issues/168)) ([4b7a466](https://github.com/godwit-email/godwit/commit/4b7a46615b0b95818443355ea534e319f50f15f7))

## [1.11.0](https://github.com/godwit-email/godwit/compare/v1.10.0...v1.11.0) (2026-10-23)


### Features

* **settings:** reorder accounts by dragging them in the settings sidebar ([#150](https://github.com/godwit-email/godwit/issues/150)) ([c39aaed](https://github.com/godwit-email/godwit/commit/c39aaed7122d6925aebe8e56c625713eca152db4))
* **wit:** redesign the Wit page (design canvas + [#154](https://github.com/godwit-email/godwit/issues/154)–[#163](https://github.com/godwit-email/godwit/issues/163)) ([#164](https://github.com/godwit-email/godwit/issues/164)) ([5fdf72a](https://github.com/godwit-email/godwit/commit/5fdf72a1a4672c6536468286153f4b57fce5ad48))
* **wit:** size history to the model's context window and compact it with a summary ([#152](https://github.com/godwit-email/godwit/issues/152)) ([e8ed318](https://github.com/godwit-email/godwit/commit/e8ed31886269333cf2d2aaaaaef24938a05e35b5))


### Bug Fixes

* **compose:** keep a change's accept/reject buttons reachable on hover ([#148](https://github.com/godwit-email/godwit/issues/148)) ([abc0a12](https://github.com/godwit-email/godwit/commit/abc0a122d3d6b5966e9a17dcbe22fbfedbc48e6e))
* **sync:** replace invalid UTF-8 in message bodies so a folder's sync can't fail ([#165](https://github.com/godwit-email/godwit/issues/165)) ([e1eb9d5](https://github.com/godwit-email/godwit/commit/e1eb9d5555a0ef1c5d96d1f7d13e6da37f0d8c0a))

## [1.10.0](https://github.com/godwit-email/godwit/compare/v1.9.0...v1.10.0) (2026-10-22)


### Features

* **wit:** tell the model the user's local time ([#145](https://github.com/godwit-email/godwit/issues/145)) ([26fd2cb](https://github.com/godwit-email/godwit/commit/26fd2cbac20f4df5d739d4db0753bb3a54e01a2e))

## [1.9.0](https://github.com/godwit-email/godwit/compare/v1.8.1...v1.9.0) (2026-10-21)


### Features

* **account:** add customizable account icons and transparent default icon ([#127](https://github.com/godwit-email/godwit/issues/127)) ([95e3445](https://github.com/godwit-email/godwit/commit/95e34454d79e942f29d119900313e2b8031cd7ec))
* **ai:** integrate Apple Intelligence as builtin plugin for small tasks and classification ([#136](https://github.com/godwit-email/godwit/issues/136)) ([b4642f2](https://github.com/godwit-email/godwit/commit/b4642f2d90dc3f5edafb7df3daf1f37621da06fa))
* **ai:** show long mail links to models as godwit://link references ([#135](https://github.com/godwit-email/godwit/issues/135)) ([b1b7ba0](https://github.com/godwit-email/godwit/commit/b1b7ba0549b0b0ce74c3f971be3a316b84c9d52e))
* **auth:** add Lark Mail as Feishu's overseas provider ([#138](https://github.com/godwit-email/godwit/issues/138)) ([633686a](https://github.com/godwit-email/godwit/commit/633686abb58b80567184d5da9bc4f164156a8212))
* **compose:** add underline, strikethrough, font controls, and autocorrect preservation ([#130](https://github.com/godwit-email/godwit/issues/130)) ([4a3f820](https://github.com/godwit-email/godwit/commit/4a3f8204ce2256c02244e611373b16a5bc204a4b))
* **signature:** shared signatures and an HTML mode for the editor ([#140](https://github.com/godwit-email/godwit/issues/140)) ([8725b95](https://github.com/godwit-email/godwit/commit/8725b9572cc338bc6eaa1f0a20d7803835712673))
* **signin:** recognize codes and buttons by how a code mail looks ([#141](https://github.com/godwit-email/godwit/issues/141)) ([2cae26c](https://github.com/godwit-email/godwit/commit/2cae26cf6d567749938e4fad88391a68b031443f))
* **wit:** add format skill to structure drafts without altering wording ([#129](https://github.com/godwit-email/godwit/issues/129)) ([5ff2e59](https://github.com/godwit-email/godwit/commit/5ff2e597d7e8d0b0a42cf600aba10571c33e7ad2))
* **wit:** support email subject in draft assist, translation, and review diffs ([#131](https://github.com/godwit-email/godwit/issues/131)) ([e58d30f](https://github.com/godwit-email/godwit/commit/e58d30f5d073c3b206332f3f0a2ee5cb068c6b0c))


### Bug Fixes

* **translate:** query installed macOS translation languages dynamically and pin active app language ([#132](https://github.com/godwit-email/godwit/issues/132)) ([c4b76a9](https://github.com/godwit-email/godwit/commit/c4b76a9ee0c5fd25610bafbcb755f3cc3e1c1fd4))
* **ui:** align and clean up wit compose action tray ([#126](https://github.com/godwit-email/godwit/issues/126)) ([a3d2d9f](https://github.com/godwit-email/godwit/commit/a3d2d9f6955fa3b7c4b6c73f9a2759d5440d5cc2))

## [1.8.1](https://github.com/godwit-email/godwit/compare/v1.8.0...v1.8.1) (2026-10-20)


### Bug Fixes

* **ai:** default omitted predicate questions to no in gen judge ([#124](https://github.com/godwit-email/godwit/issues/124)) ([6e0b48a](https://github.com/godwit-email/godwit/commit/6e0b48a2ffd4f12f738d02348ab19e25ab6e21f1))

## [1.8.0](https://github.com/godwit-email/godwit/compare/v1.7.1...v1.8.0) (2026-10-19)


### Features

* translate mail with macOS system translation ([#122](https://github.com/godwit-email/godwit/issues/122)) ([0bebd7c](https://github.com/godwit-email/godwit/commit/0bebd7cdeccbf9151ba962128cbfe1d4cc4f3730))

## [1.7.1](https://github.com/godwit-email/godwit/compare/v1.7.0...v1.7.1) (2026-10-19)


### Bug Fixes

* **ui:** color swatches in one row across the field ([#120](https://github.com/godwit-email/godwit/issues/120)) ([f85244b](https://github.com/godwit-email/godwit/commit/f85244bfcfc92a5ce61f76e95c2c317dcfbe1ffc))

## [1.7.0](https://github.com/godwit-email/godwit/compare/v1.6.0...v1.7.0) (2026-10-19)


### Features

* **i18n:** add German (de) translation ([#113](https://github.com/godwit-email/godwit/issues/113)) ([f2dd9b6](https://github.com/godwit-email/godwit/commit/f2dd9b68ee86969511874ae109d640ae9d819a96))
* **i18n:** complete mainstream LTR language support across client and core ([#115](https://github.com/godwit-email/godwit/issues/115)) ([231fa4d](https://github.com/godwit-email/godwit/commit/231fa4d84dad893ad362bd6fc38edf6d0f7296d6))
* local StartLux judge: registry model assets and the native plugin ([#90](https://github.com/godwit-email/godwit/issues/90)) ([53df493](https://github.com/godwit-email/godwit/commit/53df4931044ce12b3131453bc9ff6bd78d4f9517))
* plugin models through Godwit's SDKs (replaces [#108](https://github.com/godwit-email/godwit/issues/108)) ([#109](https://github.com/godwit-email/godwit/issues/109)) ([95eb018](https://github.com/godwit-email/godwit/commit/95eb0180654353e4e0a026a33258d6f9f0c6fb54))
* twelve label colors from Tailwind's palette ([#119](https://github.com/godwit-email/godwit/issues/119)) ([e1e4b19](https://github.com/godwit-email/godwit/commit/e1e4b19f25ee3481e86ad1fc4522b7c2ad190837))
* **wit:** model picker, reasoning, regenerate/edit, context meter ([#112](https://github.com/godwit-email/godwit/issues/112)) ([6cba34d](https://github.com/godwit-email/godwit/commit/6cba34d8fb11c6c87219a776d7effe5846ebc40f))
* **wit:** reasoning effort per conversation; Anthropic and Responses show their reasoning ([#118](https://github.com/godwit-email/godwit/issues/118)) ([24f16c2](https://github.com/godwit-email/godwit/commit/24f16c2ef73b683e25e45df1e7b85329f3d1f620))


### Bug Fixes

* **imap:** tolerate missing space after empty literal in responses ([#114](https://github.com/godwit-email/godwit/issues/114)) ([a264c15](https://github.com/godwit-email/godwit/commit/a264c15a36070a4d76f6346bbba72cb0e879a9fe))

## [1.6.0](https://github.com/godwit-email/godwit/compare/v1.5.0...v1.6.0) (2026-10-18)


### Features

* publish the plugin types as @godwit/sdk ([#110](https://github.com/godwit-email/godwit/issues/110)) ([26f0cb3](https://github.com/godwit-email/godwit/commit/26f0cb35d9386dd33de6713c2827c18210b6ad41))


### Bug Fixes

* fold only folders that map onto a sidebar row ([#106](https://github.com/godwit-email/godwit/issues/106)) ([064de01](https://github.com/godwit-email/godwit/commit/064de010e0b33619f1914187b7caff92b62bc162))
* **ui:** hairline cards and dividers; Wit page tints the material ([#105](https://github.com/godwit-email/godwit/issues/105)) ([6f44bdc](https://github.com/godwit-email/godwit/commit/6f44bdc3a89fe4d639daca488b828e0bc5eda175))

## [1.5.0](https://github.com/godwit-email/godwit/compare/v1.4.0...v1.5.0) (2026-10-17)


### Features

* account tree sidebar with nested folders ([#102](https://github.com/godwit-email/godwit/issues/102)) ([821fad1](https://github.com/godwit-email/godwit/commit/821fad1323de2496d23a1598d2c08290814b0d3a))
* per-account sync status in the top bar ([#92](https://github.com/godwit-email/godwit/issues/92)) ([6041968](https://github.com/godwit-email/godwit/commit/6041968a9dbc4a229baff04c42a1ef469ce3ea64))
* recognize sign-in codes and links in 14 languages through per-language lexicons ([#99](https://github.com/godwit-email/godwit/issues/99)) ([0c0dd54](https://github.com/godwit-email/godwit/commit/0c0dd5450d217582481ca869bba5de4045661412))
* sign-in codes and links: a built-in plugin with a banner, tray list and subject tags ([#96](https://github.com/godwit-email/godwit/issues/96)) ([64d45ec](https://github.com/godwit-email/godwit/commit/64d45ec3d513f14f14e922740b472da4cbf73f70))


### Bug Fixes

* a rescan keeps model labels until the judge answers again ([#100](https://github.com/godwit-email/godwit/issues/100)) ([06805e9](https://github.com/godwit-email/godwit/commit/06805e99b61164385940e6d46773785db77214ad))
* relaunch after an update instead of only quitting ([#93](https://github.com/godwit-email/godwit/issues/93)) ([62b7e70](https://github.com/godwit-email/godwit/commit/62b7e7052eeb8c41c8470b54b07308f7271a3c57))
* the banner's Copy and Open buttons are icons alone ([#103](https://github.com/godwit-email/godwit/issues/103)) ([7d5901d](https://github.com/godwit-email/godwit/commit/7d5901d5715e78785a32ad1a64a546cb95f1d7ba))
* **ui:** lighter window material and the panels' shadow, as the design ([#101](https://github.com/godwit-email/godwit/issues/101)) ([9ad23f9](https://github.com/godwit-email/godwit/commit/9ad23f91abcc2355db380d88a0b96f3a6a2b567a))

## [1.4.0](https://github.com/godwit-email/godwit/compare/v1.3.1...v1.4.0) (2026-10-16)


### Features

* signed macOS sender-avatar notifications ([#89](https://github.com/godwit-email/godwit/issues/89)) ([63c7ff1](https://github.com/godwit-email/godwit/commit/63c7ff1922b660ab3235cda01f2827e780e9f233))


### Bug Fixes

* **ci:** allow builds to read draft releases ([#87](https://github.com/godwit-email/godwit/issues/87)) ([5fa894f](https://github.com/godwit-email/godwit/commit/5fa894fe1349260532f4ba5d0eb562b744dd377d))

## [1.3.1](https://github.com/godwit-email/godwit/compare/v1.3.0...v1.3.1) (2026-10-16)


### Bug Fixes

* default decision threshold to 80% with a 50–95% range ([#84](https://github.com/godwit-email/godwit/issues/84)) ([99f1dbd](https://github.com/godwit-email/godwit/commit/99f1dbd9d0a656486537c44bb00b4d5815ab0a67))

## [1.3.0](https://github.com/godwit-email/godwit/compare/v1.2.0...v1.3.0) (2026-10-15)


### Features

* make the decision threshold configurable ([#82](https://github.com/godwit-email/godwit/issues/82)) ([7e7fd22](https://github.com/godwit-email/godwit/commit/7e7fd2250264cba58ccd4182bc9b0dfad09e4464))
* **ui:** refine account inputs and sidebar transitions ([#78](https://github.com/godwit-email/godwit/issues/78)) ([aae89b6](https://github.com/godwit-email/godwit/commit/aae89b68a67377f52fe9135b41e395eba1013dab))


### Bug Fixes

* **notify:** send a separate notification for each new message ([#79](https://github.com/godwit-email/godwit/issues/79)) ([fb54353](https://github.com/godwit-email/godwit/commit/fb54353c2f52e00fdaeb642a1033598f4570c639))
* **plugins:** read the plugin registry forward-compatibly ([#81](https://github.com/godwit-email/godwit/issues/81)) ([360cc40](https://github.com/godwit-email/godwit/commit/360cc40b2ce28fcb7b9f1b38c6971a82ac969f91))

## [1.2.0](https://github.com/godwit-email/godwit/compare/v1.1.0...v1.2.0) (2026-10-15)


### Features

* **plugins:** native plugins, a signed plugin directory, and translation through plugins ([#68](https://github.com/godwit-email/godwit/issues/68)) ([40bf3d7](https://github.com/godwit-email/godwit/commit/40bf3d776aa7f2cf3f97e91cdce777294be11e29))
* upgrade MyGo to 0.5.1 and improve mail rendering and i18n ([#74](https://github.com/godwit-email/godwit/issues/74)) ([1a0266f](https://github.com/godwit-email/godwit/commit/1a0266fde12ad9bb30fe2c680cb6db62c3cd9b68))


### Bug Fixes

* **ci:** select the standalone MSIX publisher with the package path ([#72](https://github.com/godwit-email/godwit/issues/72)) ([89b78a0](https://github.com/godwit-email/godwit/commit/89b78a04f54eedbb9cd691b26713a582deb6c99d))
* **ci:** use the supported Store publish input directory ([#70](https://github.com/godwit-email/godwit/issues/70)) ([a6dfb21](https://github.com/godwit-email/godwit/commit/a6dfb2112014d2759c8ca9919f0b9b3bfff2eb04))
* **dev:** isolate development data from production ([#75](https://github.com/godwit-email/godwit/issues/75)) ([8eaa551](https://github.com/godwit-email/godwit/commit/8eaa551bcfaa8e7ccfb7d2f200cadb8d43d40b91))
* **plugins:** show install progress and clarify plugin settings ([#77](https://github.com/godwit-email/godwit/issues/77)) ([60051bd](https://github.com/godwit-email/godwit/commit/60051bda9e846ef0815a083a4d515a54faf066bd))

## [1.1.0](https://github.com/godwit-email/godwit/compare/v1.0.1...v1.1.0) (2026-10-15)


### Features

* sign in with ChatGPT and Grok subscriptions as model providers ([#61](https://github.com/godwit-email/godwit/issues/61)) ([08452aa](https://github.com/godwit-email/godwit/commit/08452aa7544d6728d3baaffb9441101266d3a9a7))


### Bug Fixes

* **avatars:** prioritize apple-touch-icon links over generic icon links ([#62](https://github.com/godwit-email/godwit/issues/62)) ([78c082e](https://github.com/godwit-email/godwit/commit/78c082e9b2721e44f3ef72fb7dd9a00affed22c2))

## [1.0.1](https://github.com/godwit-email/godwit/compare/v1.0.0...v1.0.1) (2026-10-14)


### Bug Fixes

* **mail:** parse mail stylesheets with tdewolff/parse instead of douceur ([#59](https://github.com/godwit-email/godwit/issues/59)) ([ed48086](https://github.com/godwit-email/godwit/commit/ed48086b1ca17050bf92a394faccb45edc892149))

## [1.0.0](https://github.com/godwit-email/godwit/compare/v0.3.0...v1.0.0) (2026-10-13)


### Features

* **windows:** pack the Windows build as an MSIX bundle for the Microsoft Store ([#51](https://github.com/godwit-email/godwit/issues/51)) ([ae7ff70](https://github.com/godwit-email/godwit/commit/ae7ff70ff52e05c9a3896e28a9290764fdd4090d))

## [0.3.0](https://github.com/godwit-email/godwit/compare/v0.2.0...v0.3.0) (2026-10-13)


### Features

* add an independent unread app icon badge setting ([#46](https://github.com/godwit-email/godwit/issues/46)) ([1c95257](https://github.com/godwit-email/godwit/commit/1c952577002b0380571770cb99af4775f0a651b5))
* add sender favicons and Gravatar avatars ([#49](https://github.com/godwit-email/godwit/issues/49)) ([6576633](https://github.com/godwit-email/godwit/commit/6576633dcbaf760669ec68081936871da74c4000))
* **labels:** email labels, set by the model and by hand ([#48](https://github.com/godwit-email/godwit/issues/48)) ([0a7b4b7](https://github.com/godwit-email/godwit/commit/0a7b4b7d8bf75552b7148bbfefedd9d36fc0a4c4))


### Bug Fixes

* **avatars:** cached icons first, a loading pulse, colored initials ([#54](https://github.com/godwit-email/godwit/issues/54)) ([e00dab7](https://github.com/godwit-email/godwit/commit/e00dab705bdbb67cf22c0468ea8473e8df783da6))
* **labels:** reorder labels with a List (ListState.Reorder) ([#53](https://github.com/godwit-email/godwit/issues/53)) ([26dcbae](https://github.com/godwit-email/godwit/commit/26dcbae24b4541b00b02fa8aa1b3e10281a30468))

## [0.2.0](https://github.com/godwit-email/godwit/compare/v0.1.0...v0.2.0) (2026-10-12)


### Features

* **menu:** add Settings… and Check for Updates… to the macOS app menu ([#43](https://github.com/godwit-email/godwit/issues/43)) ([eb175a4](https://github.com/godwit-email/godwit/commit/eb175a4575b153c944ad32526926ba157093efa4))


### Bug Fixes

* show Apache-2.0 where the app states its license ([#44](https://github.com/godwit-email/godwit/issues/44)) ([15e0b64](https://github.com/godwit-email/godwit/commit/15e0b64ada558f5af09338f995135169abfefc8d))

## [0.1.0](https://github.com/godwit-email/godwit/compare/v0.0.0...v0.1.0) (2026-10-12)


### Features

* **notify:** show sender, subject and snippet in new-mail notifications ([#37](https://github.com/godwit-email/godwit/issues/37)) ([7930e0b](https://github.com/godwit-email/godwit/commit/7930e0b98591843013cf704265259235bdaef557))
* onboarding and dialog polish (confetti, unified dialog, theme at launch) ([#38](https://github.com/godwit-email/godwit/issues/38)) ([f2a38bd](https://github.com/godwit-email/godwit/commit/f2a38bdc0a16df41a19680f093b1c245acd6d022))
* **reader:** mail styles that follow the theme, links that open; sidebar and list polish ([#40](https://github.com/godwit-email/godwit/issues/40)) ([4c217a0](https://github.com/godwit-email/godwit/commit/4c217a08f7a2ba9511398c4ef801ce96a4a4ea41))
* remote mail images through a privacy proxy, disk cache and prefetch ([#39](https://github.com/godwit-email/godwit/issues/39)) ([aecf8dc](https://github.com/godwit-email/godwit/commit/aecf8dcf5589eaa09ddf47c4607f65632210ff28))


### Bug Fixes

* **auth:** sign in to Outlook through the consumers endpoint ([#35](https://github.com/godwit-email/godwit/issues/35)) ([153a9b3](https://github.com/godwit-email/godwit/commit/153a9b3405eb626a6d64719b0002c2f9047b7b55))
* **release:** install web dependencies before building ([#29](https://github.com/godwit-email/godwit/issues/29)) ([cf80638](https://github.com/godwit-email/godwit/commit/cf8063827f5073dfb247f917a901a080dcad8c83))
* **site:** match demo window chrome to the browser platform ([#32](https://github.com/godwit-email/godwit/issues/32)) ([ca3b281](https://github.com/godwit-email/godwit/commit/ca3b281885ebc0d204f688ebbe7ab67a87e231de))

## 0.0.0 (2026-10-12)


### Features

* **ai:** AI and Wit — Genkit engine, skills, gateway, approvals, Ask and Assist ([#4](https://github.com/godwit-email/godwit/issues/4)) ([8a7a367](https://github.com/godwit-email/godwit/commit/8a7a36791854ceae238eb1b731153ea56ef4c4b1))
* **app:** inset page panel and mail sidebar matching the design ([#12](https://github.com/godwit-email/godwit/issues/12)) ([d021ecb](https://github.com/godwit-email/godwit/commit/d021ecb38f707ef3330158ea5391b83d75f2b307))
* **app:** native desktop GUI on mygo ([#6](https://github.com/godwit-email/godwit/issues/6)) ([df45cc9](https://github.com/godwit-email/godwit/commit/df45cc96ccf812a32c7120e4322d8ed68f6d8d42))
* **app:** onboarding's brand shows the Godwit logo, not a mail icon ([#10](https://github.com/godwit-email/godwit/issues/10)) ([12537b7](https://github.com/godwit-email/godwit/commit/12537b76c2914b360b5f94c38f05540b7c5fe0f5))
* **compose:** full compose in the web window, minus Wit ([#15](https://github.com/godwit-email/godwit/issues/15)) ([56942cc](https://github.com/godwit-email/godwit/commit/56942cceea599158df2e388005eef69c7319386d))
* **compose:** Wit in the compose window, opened from every entry point ([#16](https://github.com/godwit-email/godwit/issues/16)) ([1a21c5f](https://github.com/godwit-email/godwit/commit/1a21c5fa734a49b1834077d311d00070c9960447))
* **core:** account onboarding — provider detection, connection check, Outlook OAuth, re-login ([#2](https://github.com/godwit-email/godwit/issues/2)) ([014b82e](https://github.com/godwit-email/godwit/commit/014b82e14aeaa9129fe47802374a1939f2425adc))
* **core:** core mail engine — store, MIME, sync, local-first ops, outbox, workers ([#1](https://github.com/godwit-email/godwit/issues/1)) ([0cf24e5](https://github.com/godwit-email/godwit/commit/0cf24e51a5174c4969c4e6832eff94784e006e0f))
* **kit:** shadcn-style UI kit with motion, app migration, dev gallery ([#13](https://github.com/godwit-email/godwit/issues/13)) ([bb54227](https://github.com/godwit-email/godwit/commit/bb5422752472ebe4e3e6648661fe10d7ee4d5ae4))
* **models:** model services with presets, probing, stable refs, the Responses API and a small-task model ([#7](https://github.com/godwit-email/godwit/issues/7)) ([a0604a8](https://github.com/godwit-email/godwit/commit/a0604a817049a4eb4c79204f853b4c4dd78dd501))
* **plugins:** plugin runtime (goja) and MCP client ([#5](https://github.com/godwit-email/godwit/issues/5)) ([f2f3ed4](https://github.com/godwit-email/godwit/commit/f2f3ed4a7af3e426f91965f5b65e4b8cffc560c3))
* **reader:** message bodies as sandboxed web pages ([#18](https://github.com/godwit-email/godwit/issues/18)) ([d0481a2](https://github.com/godwit-email/godwit/commit/d0481a284ec5751edbe90bb844273844defebd4f))
* **rpc:** headless mode, the Local API (JSON-RPC) and godwit mcp ([#8](https://github.com/godwit-email/godwit/issues/8)) ([5b9ac77](https://github.com/godwit-email/godwit/commit/5b9ac771f907e9bff4e18d6da4bb92f87ba6bb65))
* **site:** godwit.email with updates served from R2 ([#28](https://github.com/godwit-email/godwit/issues/28)) ([15f8632](https://github.com/godwit-email/godwit/commit/15f86328784666f4d39c84aa9b37091e31b312e8))
* **ui:** align the UI 1:1 with the design, with this period's design features ([#19](https://github.com/godwit-email/godwit/issues/19)) ([2aa19dc](https://github.com/godwit-email/godwit/commit/2aa19dceb36995e4d04bb5f39553dd14373d748b))
* **ui:** card layout on the window material, resize grips ([#24](https://github.com/godwit-email/godwit/issues/24)) ([372865a](https://github.com/godwit-email/godwit/commit/372865a8ab9c62b26c7fb38df1748aae8871c9cf))
* **webui:** embedded web pages, with the Wit page as one ([#17](https://github.com/godwit-email/godwit/issues/17)) ([bf19ab9](https://github.com/godwit-email/godwit/commit/bf19ab99b6d95b9fe3e95f06a41464ef0abebc12))
* **webui:** web UI foundation and the compose window skeleton ([#14](https://github.com/godwit-email/godwit/issues/14)) ([129e052](https://github.com/godwit-email/godwit/commit/129e0520e4ce12c22100428797dfa82fcc2468a4))
* **wit:** read_attachment tool, so the agent can read PDF/Office/CSV attachments ([#23](https://github.com/godwit-email/godwit/issues/23)) ([8173d7f](https://github.com/godwit-email/godwit/commit/8173d7fe2070a9435e5d3f3aa913aafe79377cfe))


### Bug Fixes

* **cmd:** macOS top bar is 44pt, with the traffic lights centered in it ([#11](https://github.com/godwit-email/godwit/issues/11)) ([1852e34](https://github.com/godwit-email/godwit/commit/1852e3488b8f9563695287a50b07c89873ec3b43))
