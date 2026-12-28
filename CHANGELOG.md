# Changelog

## [0.32.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.31.0...v0.32.0) (2026-12-28)


### Features

* **inference:** Align provider with infr-api v1.48.0 ([#606](https://github.com/coreweave/terraform-provider-coreweave/issues/606)) ([51e3fd3](https://github.com/coreweave/terraform-provider-coreweave/commit/51e3fd350ce397d616f9e40ae65146c85a7833ea))


### Bug Fixes

* **client:** Retry only transient API failures ([#614](https://github.com/coreweave/terraform-provider-coreweave/issues/614)) ([6e72ef4](https://github.com/coreweave/terraform-provider-coreweave/commit/6e72ef422995920ad42dc0d6a042f9659a516049))
* **object_storage:** preserve IAM group membership in S3 credentials ([#630](https://github.com/coreweave/terraform-provider-coreweave/issues/630)) ([af4ed51](https://github.com/coreweave/terraform-provider-coreweave/commit/af4ed51d8b621eccd1b93166e8755f24df5cf5a7))


### Documentation

* **container_registry:** use a General Access zone in examples (DOCS-4418) ([#627](https://github.com/coreweave/terraform-provider-coreweave/issues/627)) ([801235e](https://github.com/coreweave/terraform-provider-coreweave/commit/801235e2042f237c2b120a2a83eb2b7686179af3))
* **observability:** fix credentials_version punctuation for HTTPS and S3 (TR-157) ([#628](https://github.com/coreweave/terraform-provider-coreweave/issues/628)) ([73e03a0](https://github.com/coreweave/terraform-provider-coreweave/commit/73e03a0dd08cdfa733b747e1f8ac581fd3c46883))


### Dependency Updates

* **cks:** update cks generated clients ([#635](https://github.com/coreweave/terraform-provider-coreweave/issues/635)) ([4baa70c](https://github.com/coreweave/terraform-provider-coreweave/commit/4baa70c0b6a543b17a1de05c0378aae2e394e248))
* **container_registry:** update container-registry-api generated clients ([#622](https://github.com/coreweave/terraform-provider-coreweave/issues/622)) ([6775218](https://github.com/coreweave/terraform-provider-coreweave/commit/67752182a8535440ee254c8bda8ce10a9fa60527))
* **networking:** update networking generated clients ([#625](https://github.com/coreweave/terraform-provider-coreweave/issues/625)) ([a2c617b](https://github.com/coreweave/terraform-provider-coreweave/commit/a2c617ba6099ee3ddc7ad6d18baf96f7de5d6cf1))
* **networking:** update networking generated clients ([#638](https://github.com/coreweave/terraform-provider-coreweave/issues/638)) ([eee300d](https://github.com/coreweave/terraform-provider-coreweave/commit/eee300ddef374fe5b45fe44ddff78ac1cf7ce5fa))
* **object_storage:** update cwobject generated clients ([#640](https://github.com/coreweave/terraform-provider-coreweave/issues/640)) ([39ebbc2](https://github.com/coreweave/terraform-provider-coreweave/commit/39ebbc2a3116b11cb3c1eb23e82d274155930765))
* update aws sdk ([#636](https://github.com/coreweave/terraform-provider-coreweave/issues/636)) ([cf12e3b](https://github.com/coreweave/terraform-provider-coreweave/commit/cf12e3b14f4bfc03d59f5e90be2c3b753f695434))
* update go dependencies ([#634](https://github.com/coreweave/terraform-provider-coreweave/issues/634)) ([2b858d7](https://github.com/coreweave/terraform-provider-coreweave/commit/2b858d76726024c0d1971f9e5e5b1f48e5924a2c))
* update module github.com/zclconf/go-cty ( v1.20.0 → v1.20.1 ) ([#633](https://github.com/coreweave/terraform-provider-coreweave/issues/633)) ([7c8cced](https://github.com/coreweave/terraform-provider-coreweave/commit/7c8cced1f91f8c99ac58df5bf276a6e0eb2cecf1))

## [0.31.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.30.0...v0.31.0) (2026-12-18)


### Features

* expose the provider constructor for Go consumers ([#574](https://github.com/coreweave/terraform-provider-coreweave/issues/574)) ([19847c3](https://github.com/coreweave/terraform-provider-coreweave/commit/19847c30dd08e8ce89bb5ca6c4ead8e4db26ec08))
* **iam:** manage service account activation state ([#577](https://github.com/coreweave/terraform-provider-coreweave/issues/577)) ([13eabb4](https://github.com/coreweave/terraform-provider-coreweave/commit/13eabb40cd4a1e0b5754cbd1c21fa543f0e223d3))
* **object_storage:** add metadata_table_enabled to bucket settings ([#576](https://github.com/coreweave/terraform-provider-coreweave/issues/576)) ([24197e8](https://github.com/coreweave/terraform-provider-coreweave/commit/24197e821e7e5c6d4f036a2b86fed62a78b18afe))
* **observability:** telemetry relay endpoints, pipelines and streams ([#476](https://github.com/coreweave/terraform-provider-coreweave/issues/476)) ([21397f7](https://github.com/coreweave/terraform-provider-coreweave/commit/21397f78c4e421767f4b569c7ce6824c61b7c3fa))
* **sandbox:** add managed runner update action ([#518](https://github.com/coreweave/terraform-provider-coreweave/issues/518)) ([7611a0a](https://github.com/coreweave/terraform-provider-coreweave/commit/7611a0abd66fad0cf6385fb66d5be2f102cba12b))


### Bug Fixes

* **ci:** stream non-blocking acceptance test logs ([#570](https://github.com/coreweave/terraform-provider-coreweave/issues/570)) ([562bfa8](https://github.com/coreweave/terraform-provider-coreweave/commit/562bfa8f1e4ac8ff006e63ebfa991f38148aaa0d))
* **cks_cluster:** Define all the oidc vars ([#525](https://github.com/coreweave/terraform-provider-coreweave/issues/525)) ([7110620](https://github.com/coreweave/terraform-provider-coreweave/commit/711062021b5163a7d5f923b1b90c3a949e1881a3))
* **networking:** plan false for empty VPC ingress and egress objects ([#616](https://github.com/coreweave/terraform-provider-coreweave/issues/616)) ([31e28db](https://github.com/coreweave/terraform-provider-coreweave/commit/31e28db35fc63dc9c55217cba9cf6a591ccb8381))
* use data source wording in data source configure errors ([#533](https://github.com/coreweave/terraform-provider-coreweave/issues/533)) ([3a848a8](https://github.com/coreweave/terraform-provider-coreweave/commit/3a848a8919fe288e65573611ed5555b4ebd38203))


### Dependency Updates

* **cks:** update cks generated clients ([#621](https://github.com/coreweave/terraform-provider-coreweave/issues/621)) ([c01d50e](https://github.com/coreweave/terraform-provider-coreweave/commit/c01d50e6055cbccd34eabe7bd19b4393fcfc1999))
* update aws sdk ([#591](https://github.com/coreweave/terraform-provider-coreweave/issues/591)) ([b04d32f](https://github.com/coreweave/terraform-provider-coreweave/commit/b04d32f98f4533854bc9a1589616d371b4332cae))
* update go ( 1.27.4 → 1.27.5 ) ([#615](https://github.com/coreweave/terraform-provider-coreweave/issues/615)) ([d88db9c](https://github.com/coreweave/terraform-provider-coreweave/commit/d88db9cd8b608f7ce42623169b1722b3f84de5fc))
* update terraform plugin libraries ([#620](https://github.com/coreweave/terraform-provider-coreweave/issues/620)) ([68982b4](https://github.com/coreweave/terraform-provider-coreweave/commit/68982b4554c5e6d4535fb10f0149030392ae3ab6))

## [0.30.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.29.0...v0.30.0) (2026-12-11)


### Features

* add service account resource ([#530](https://github.com/coreweave/terraform-provider-coreweave/issues/530)) ([df1a2ae](https://github.com/coreweave/terraform-provider-coreweave/commit/df1a2ae58fba68c02072cf09e86a912f15e6e8e5))
* **iam:** add access policy resource ([#572](https://github.com/coreweave/terraform-provider-coreweave/issues/572)) ([8ffd1ad](https://github.com/coreweave/terraform-provider-coreweave/commit/8ffd1adbb143c465fb25b372278147e0c0327e34))
* **iam:** add access policy roles data source ([#578](https://github.com/coreweave/terraform-provider-coreweave/issues/578)) ([87f2099](https://github.com/coreweave/terraform-provider-coreweave/commit/87f20994f9a0a1264643cc50cddd8b0e80a2704b))
* **workload-federation:** service account OIDC trust config resource ([#531](https://github.com/coreweave/terraform-provider-coreweave/issues/531)) ([d6f2e96](https://github.com/coreweave/terraform-provider-coreweave/commit/d6f2e96355feb4c3e95b1967da975194339d0a17))


### Bug Fixes

* **iam:** preserve normalized OIDC trust config CEL ([#589](https://github.com/coreweave/terraform-provider-coreweave/issues/589)) ([d9d95bd](https://github.com/coreweave/terraform-provider-coreweave/commit/d9d95bdc52465d43ca6fb4f182f80c632569a86e))
* **inference:** Complete updates once resources are applied ([#556](https://github.com/coreweave/terraform-provider-coreweave/issues/556)) ([b4fa8d8](https://github.com/coreweave/terraform-provider-coreweave/commit/b4fa8d84021341b1c68c380130fff22b0780f414))
* **inference:** Correct autoscaling priority range ([#580](https://github.com/coreweave/terraform-provider-coreweave/issues/580)) ([f2f0359](https://github.com/coreweave/terraform-provider-coreweave/commit/f2f03594071b9c825c8da24d7d2d3fa89d32ad88))


### Dependency Updates

* **container_registry:** update container-registry-api generated clients - abandoned ([#523](https://github.com/coreweave/terraform-provider-coreweave/issues/523)) ([4552ffd](https://github.com/coreweave/terraform-provider-coreweave/commit/4552ffd4e28759fd0135debf1c9847e336404800))
* update go ( 1.27.2 → 1.27.4 ) ([#595](https://github.com/coreweave/terraform-provider-coreweave/issues/595)) ([23b5dd6](https://github.com/coreweave/terraform-provider-coreweave/commit/23b5dd6775dc2483367aa4ff1c28c112b30daff2))
* update go dependencies ([#596](https://github.com/coreweave/terraform-provider-coreweave/issues/596)) ([86e2e1a](https://github.com/coreweave/terraform-provider-coreweave/commit/86e2e1a0ca3db4de515e12017efa21af009091d4))

## [0.29.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.28.0...v0.29.0) (2026-11-06)


### Features

* **inference:** allow 32- and 64-GPU instances ([#534](https://github.com/coreweave/terraform-provider-coreweave/issues/534)) ([145180a](https://github.com/coreweave/terraform-provider-coreweave/commit/145180a4a76e5bbdca1f7acef8b9d6293125d8b7))
* **inference:** configure prefill/decode pools ([#535](https://github.com/coreweave/terraform-provider-coreweave/issues/535)) ([1c84793](https://github.com/coreweave/terraform-provider-coreweave/commit/1c84793de62e234fd25c4c6dac900878615b57c2))


### Bug Fixes

* **release:** use draft-aware lookup before publishing ([#548](https://github.com/coreweave/terraform-provider-coreweave/issues/548)) ([0067f93](https://github.com/coreweave/terraform-provider-coreweave/commit/0067f9389975ef59b2df6d05b6cee66ad812e860))

## [0.28.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.27.0...v0.28.0) (2026-11-04)


### Features

* **networking:** add support for VPC dhcp.dns.search_domains field ([#527](https://github.com/coreweave/terraform-provider-coreweave/issues/527)) ([1797da5](https://github.com/coreweave/terraform-provider-coreweave/commit/1797da5e042b6efd3d29bb1ad265822387819a05))

## [0.27.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.26.0...v0.27.0) (2026-11-03)


### Features

* **cks:** add private access support ([#539](https://github.com/coreweave/terraform-provider-coreweave/issues/539)) ([9b2b44a](https://github.com/coreweave/terraform-provider-coreweave/commit/9b2b44ad7f472593847017386c24215945dfeaa6))
* **inference:** expose runtime engine lifecycle in deployment parameters ([#543](https://github.com/coreweave/terraform-provider-coreweave/issues/543)) ([4ee4936](https://github.com/coreweave/terraform-provider-coreweave/commit/4ee493669bf18d7cfa4e30911d85f6708b58e674))
* **inference:** support HotLoad operations and deployment Terraform configuration ([#456](https://github.com/coreweave/terraform-provider-coreweave/issues/456)) ([3c82c5b](https://github.com/coreweave/terraform-provider-coreweave/commit/3c82c5bb5494a9ef16fbfa88a920e868a6532440))
* **sandbox:** support managed runner affinity overrides ([#511](https://github.com/coreweave/terraform-provider-coreweave/issues/511)) ([10088b7](https://github.com/coreweave/terraform-provider-coreweave/commit/10088b7ea6300135efc905d26944f809198b010a))


### Dependency Updates

* **cks:** update module buf.build/gen/go/coreweave/cks/connectrpc/go/v2 ( v2.0.0-20261014193236-69d4f39faca7.1 → v2.0.1-20261014193236-69d4f39faca7.1 ) ([#516](https://github.com/coreweave/terraform-provider-coreweave/issues/516)) ([30fa298](https://github.com/coreweave/terraform-provider-coreweave/commit/30fa298583a7042151e095a7da508dad4d7207d0))
* **container_registry:** update module buf.build/gen/go/coreweave/container-registry-api/connectrpc/go/v2 ( v2.0.0-20261009031350-4d1490e50ed8.1 → v2.0.1-20261009031350-4d1490e50ed8.1 ) ([#517](https://github.com/coreweave/terraform-provider-coreweave/issues/517)) ([e205c0f](https://github.com/coreweave/terraform-provider-coreweave/commit/e205c0f10fa38da0095e984f9998700b5706ebd6))
* **sandbox:** update module buf.build/gen/go/coreweave/sandbox/connectrpc/go/v2 ( v2.0.0-20261015202918-7074ae5be483.1 → v2.0.1-20261015202918-7074ae5be483.1 ) ([#508](https://github.com/coreweave/terraform-provider-coreweave/issues/508)) ([783037f](https://github.com/coreweave/terraform-provider-coreweave/commit/783037f1639e1374672aa630caedaf61201e7c16))
* update aws sdk ([#515](https://github.com/coreweave/terraform-provider-coreweave/issues/515)) ([33bbb38](https://github.com/coreweave/terraform-provider-coreweave/commit/33bbb38ed3b10364f036187662b5d9d7f27b8af9))
* update aws sdk ([#520](https://github.com/coreweave/terraform-provider-coreweave/issues/520)) ([db8880d](https://github.com/coreweave/terraform-provider-coreweave/commit/db8880d4e7cd24df0506a049e39d58ab6b3265a5))

## [0.26.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.25.0...v0.26.0) (2026-10-15)


### Features

* **cks:** add Kubernetes API access configuration ([#453](https://github.com/coreweave/terraform-provider-coreweave/issues/453)) ([7708b3b](https://github.com/coreweave/terraform-provider-coreweave/commit/7708b3b1fd97f644c492a5970c75d7461032cae4))


### Bug Fixes

* **deps:** refresh nonmajor Go libraries ([#498](https://github.com/coreweave/terraform-provider-coreweave/issues/498)) ([30abe75](https://github.com/coreweave/terraform-provider-coreweave/commit/30abe7574aaf9715f59941fabb5817d6329eee79))
* **deps:** upgrade AWS SDK and Smithy together ([#497](https://github.com/coreweave/terraform-provider-coreweave/issues/497)) ([529bec9](https://github.com/coreweave/terraform-provider-coreweave/commit/529bec913cc7b1eab4f47eff3b7cfce9d1f48fd0))
* **deps:** upgrade compatible Terraform plugin libraries ([#495](https://github.com/coreweave/terraform-provider-coreweave/issues/495)) ([3c2433e](https://github.com/coreweave/terraform-provider-coreweave/commit/3c2433e5eb7e9008bdd6d148b025fa0d361827bf))
* **deps:** upgrade longrunning and fix Renovate tidy ([#499](https://github.com/coreweave/terraform-provider-coreweave/issues/499)) ([604bd5f](https://github.com/coreweave/terraform-provider-coreweave/commit/604bd5f731d978df10cfcafad1b1baa5615f08f2))
* **deps:** upgrade paired generated API clients ([#496](https://github.com/coreweave/terraform-provider-coreweave/issues/496)) ([7d4f3e8](https://github.com/coreweave/terraform-provider-coreweave/commit/7d4f3e84cb74d312fc3c78b4b1527282a3dc7538))


### Documentation

* fix generated schema typography for DOCS-3263 ([#493](https://github.com/coreweave/terraform-provider-coreweave/issues/493)) ([061881c](https://github.com/coreweave/terraform-provider-coreweave/commit/061881c84968a8e919e35dbcbcaa778c412992a8))

## [0.25.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.24.0...v0.25.0) (2026-10-13)


### Features

* **container_registry:** add sub-provider ([#458](https://github.com/coreweave/terraform-provider-coreweave/issues/458)) ([b64c278](https://github.com/coreweave/terraform-provider-coreweave/commit/b64c2785b17835f1c99c1d2c5c95181c8a59f333))
* **inference:** Wait for the STATUS_UPDATING rollout to complete on update ([#449](https://github.com/coreweave/terraform-provider-coreweave/issues/449)) ([de8c5e0](https://github.com/coreweave/terraform-provider-coreweave/commit/de8c5e0ef15df7e9bfe9084c202f1049bc610d62))
* **object_storage:** add bucket capacity caps support to Terraform ([#447](https://github.com/coreweave/terraform-provider-coreweave/issues/447)) ([1ea6d4c](https://github.com/coreweave/terraform-provider-coreweave/commit/1ea6d4cb7a33b43c14b62151030347c84ea4c724))


### Bug Fixes

* issuer-url shouldn't be unknown when updating cluster state ([#455](https://github.com/coreweave/terraform-provider-coreweave/issues/455)) ([81eeb2b](https://github.com/coreweave/terraform-provider-coreweave/commit/81eeb2b40cb0c2294e0a58c4610b1b104d5247b8))
* **object_storage:** add missing principals to raw bucket policy test ([#459](https://github.com/coreweave/terraform-provider-coreweave/issues/459)) ([07cc3f8](https://github.com/coreweave/terraform-provider-coreweave/commit/07cc3f895ddf4c2e16d7aa2c0841f193498b1d29))
* **sandbox:** support renamed HTTPS policy fields ([#451](https://github.com/coreweave/terraform-provider-coreweave/issues/451)) ([ddeaba1](https://github.com/coreweave/terraform-provider-coreweave/commit/ddeaba1a1749ee2f40eb8316189d87e8a4661c88))

## [0.24.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.23.0...v0.24.0) (2026-09-11)


### Features

* **object-storage:** manage individual access keys ([#443](https://github.com/coreweave/terraform-provider-coreweave/issues/443)) ([c889605](https://github.com/coreweave/terraform-provider-coreweave/commit/c88960590f30fa06d49485528cd29703b6524b45))
* **sandbox:** add v1 managed runner resource ([#440](https://github.com/coreweave/terraform-provider-coreweave/issues/440)) ([8eb913e](https://github.com/coreweave/terraform-provider-coreweave/commit/8eb913ebf3685dd2e0a5f075b38f7962f216816c))


### Documentation

* **object-storage:** complete native inventory example ([#441](https://github.com/coreweave/terraform-provider-coreweave/issues/441)) ([8a7272c](https://github.com/coreweave/terraform-provider-coreweave/commit/8a7272c31fee5f75307743b29395ed0a7fc938eb))

## [0.23.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.22.1...v0.23.0) (2026-09-03)


### Features

* **auth:** add refreshable access token source support ([#424](https://github.com/coreweave/terraform-provider-coreweave/issues/424)) ([571c5e4](https://github.com/coreweave/terraform-provider-coreweave/commit/571c5e437b3d5b1a476689c9809c001b5982374f))
* **inference:** Sync inference proto and enforce gateway name length ([#422](https://github.com/coreweave/terraform-provider-coreweave/issues/422)) ([595b733](https://github.com/coreweave/terraform-provider-coreweave/commit/595b733531cbe828ae395441282ccc612ad257e2))
* **inference:** Use ResourcesApplied condition for inference deployments create and update ([#427](https://github.com/coreweave/terraform-provider-coreweave/issues/427)) ([6b7c61b](https://github.com/coreweave/terraform-provider-coreweave/commit/6b7c61b2ee93b36de3c816bb9eed6374c27ebc05))
* **workload_federation:** add OIDC config resource ([#417](https://github.com/coreweave/terraform-provider-coreweave/issues/417)) ([1f295ae](https://github.com/coreweave/terraform-provider-coreweave/commit/1f295ae947e4448a095c63210f524474ec96ac43))
* **workload-federation:** add OIDC config data source ([#436](https://github.com/coreweave/terraform-provider-coreweave/issues/436)) ([945eef9](https://github.com/coreweave/terraform-provider-coreweave/commit/945eef9c192dee6df0d9ac6eafc7d3ce09c51277))


### Bug Fixes

* **object_storage:** bound bucket creation reconciliation ([#426](https://github.com/coreweave/terraform-provider-coreweave/issues/426)) ([163a648](https://github.com/coreweave/terraform-provider-coreweave/commit/163a6484b52cef56c3b0be7abdbf3ba50f1fa98f))
* **object_storage:** retry post-create InvalidRegion updates ([#432](https://github.com/coreweave/terraform-provider-coreweave/issues/432)) ([7f815af](https://github.com/coreweave/terraform-provider-coreweave/commit/7f815afdd68291c32f99d8d4d863adfb7b66c870))

## [0.22.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.22.0...v0.22.1) (2026-08-27)


### Bug Fixes

* **object_storage:** preserve untagged buckets in state ([#407](https://github.com/coreweave/terraform-provider-coreweave/issues/407)) ([d0982a5](https://github.com/coreweave/terraform-provider-coreweave/commit/d0982a5eb5ea449541dadd4f38dab09b9fa05bf1))
* **object_storage:** retry InvalidRegion after creating tagged buckets ([56c9c62](https://github.com/coreweave/terraform-provider-coreweave/commit/56c9c62663c1b2109b34dc5eeb370d692864e2ae))

## [0.22.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.21.0...v0.22.0) (2026-08-26)


### Features

* add caller identity data source ([#416](https://github.com/coreweave/terraform-provider-coreweave/issues/416)) ([56a5d2a](https://github.com/coreweave/terraform-provider-coreweave/commit/56a5d2abb377c090cb3575b3804f49c9e94187fa))


### Bug Fixes

* **inference:** Drop support for customer capacity claim type ([#376](https://github.com/coreweave/terraform-provider-coreweave/issues/376)) ([88844b1](https://github.com/coreweave/terraform-provider-coreweave/commit/88844b1da8fab76317950025eec8685c16b137a2))
* **object_storage:** preserve bucket policy conditions ([#409](https://github.com/coreweave/terraform-provider-coreweave/issues/409)) ([4d1103c](https://github.com/coreweave/terraform-provider-coreweave/commit/4d1103c48fa1f59a5996be274d13e752cbd0df20))
* **object_storage:** propagate policy conversion diagnostics ([#415](https://github.com/coreweave/terraform-provider-coreweave/issues/415)) ([e4db5a5](https://github.com/coreweave/terraform-provider-coreweave/commit/e4db5a5c4de607df7adeb6f59c7fe6a29300a066))

## [0.21.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.20.0...v0.21.0) (2026-08-18)


### Features

* **object_storage:** add support for bucket archive settings ([#381](https://github.com/coreweave/terraform-provider-coreweave/issues/381)) ([9b5acc0](https://github.com/coreweave/terraform-provider-coreweave/commit/9b5acc0a01c92da8f7d6325df083a677642fd7ce))


### Dependency Updates

* update go ( 1.26.5 → 1.26.6 ) ([#392](https://github.com/coreweave/terraform-provider-coreweave/issues/392)) ([2b5e9f3](https://github.com/coreweave/terraform-provider-coreweave/commit/2b5e9f3de2a8c3772ee59c8ab245f518dc3b41de))
* update google.golang.org/genproto/googleapis ( 8636f87 → ec0a776 ) ([#370](https://github.com/coreweave/terraform-provider-coreweave/issues/370)) ([789038b](https://github.com/coreweave/terraform-provider-coreweave/commit/789038beca27c28c04d616880169e8e796a82209))

## [0.20.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.19.0...v0.20.0) (2026-08-14)


### Features

* **inference:** Validate engine against API-advertised engines instead of a hardcoded list ([#389](https://github.com/coreweave/terraform-provider-coreweave/issues/389)) ([81d9a65](https://github.com/coreweave/terraform-provider-coreweave/commit/81d9a6550ecaf3be14902c332a656679e6e3db58))


### Dependency Updates

* update Go to 1.26.5 ([#377](https://github.com/coreweave/terraform-provider-coreweave/issues/377)) ([1e39f7a](https://github.com/coreweave/terraform-provider-coreweave/commit/1e39f7a20934cac47c56b22038b822653a6e323e))

## [0.19.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.18.0...v0.19.0) (2026-07-23)


### Features

* **cks:** add kubelet configuration overrides to cks_cluster ([#346](https://github.com/coreweave/terraform-provider-coreweave/issues/346)) ([662325d](https://github.com/coreweave/terraform-provider-coreweave/commit/662325d5ea6100bbda46bcabd589f9cedf550d62))


### Bug Fixes

* **object_storage:** isolate S3 client from AWS configuration ([#356](https://github.com/coreweave/terraform-provider-coreweave/issues/356)) ([728fc6b](https://github.com/coreweave/terraform-provider-coreweave/commit/728fc6b47d7d481a7acddff52cfc59f8ebe8ae0a))
* **object_storage:** use `Current` (not `Latest`) for bucket inventory included_object_versions ([#359](https://github.com/coreweave/terraform-provider-coreweave/issues/359)) ([7af403d](https://github.com/coreweave/terraform-provider-coreweave/commit/7af403dc6015c5e1945b378aa10bc3ff12e52e9a))

## [0.18.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.17.0...v0.18.0) (2026-07-14)


### Features

* **inference:** support runtime engine env ([#347](https://github.com/coreweave/terraform-provider-coreweave/issues/347)) ([46b4d00](https://github.com/coreweave/terraform-provider-coreweave/commit/46b4d0009ab9813253ab9ea043b203153df063d0))
* **object_storage:** Add bucket inventory resource ([#345](https://github.com/coreweave/terraform-provider-coreweave/issues/345)) ([e311ef7](https://github.com/coreweave/terraform-provider-coreweave/commit/e311ef7e5306ffc7b71669a8a01c81c7adfde010))


### Bug Fixes

* **inference:** Preserve observed status fields across updates ([#344](https://github.com/coreweave/terraform-provider-coreweave/issues/344)) ([6001160](https://github.com/coreweave/terraform-provider-coreweave/commit/6001160ece4b712035c79413c0b1aa3a7363df29))


### Documentation

* **network:** updates from SME feedback ([#339](https://github.com/coreweave/terraform-provider-coreweave/issues/339)) ([a85c813](https://github.com/coreweave/terraform-provider-coreweave/commit/a85c813b85926c9c7ce30eab6c032dfa333e0a7c))

## [0.17.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.16.0...v0.17.0) (2026-07-01)


### Features

* **inference:** Add support for dynamo-vllm runtime engine ([#342](https://github.com/coreweave/terraform-provider-coreweave/issues/342)) ([71070f3](https://github.com/coreweave/terraform-provider-coreweave/commit/71070f364deee8e654ff95549c9ea65cace708e6))

## [0.16.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.15.2...v0.16.0) (2026-06-30)


### Features

* **cks:** add support for cks tailscale integration ([#293](https://github.com/coreweave/terraform-provider-coreweave/issues/293)) ([c13a02d](https://github.com/coreweave/terraform-provider-coreweave/commit/c13a02d71a48f1cbf42d16f9142391c54f3a5782))

## [0.15.2](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.15.1...v0.15.2) (2026-06-30)


### Bug Fixes

* **inference:** Allow W&B server_url without api_key on gateways ([#337](https://github.com/coreweave/terraform-provider-coreweave/issues/337)) ([fe9def8](https://github.com/coreweave/terraform-provider-coreweave/commit/fe9def8e89fb1779939d76331be2ffee729527da))

## [0.15.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.15.0...v0.15.1) (2026-06-29)


### Documentation

* apply Terraform reference clarity edits from coreweave/docs[#3246](https://github.com/coreweave/terraform-provider-coreweave/issues/3246) ([#332](https://github.com/coreweave/terraform-provider-coreweave/issues/332)) ([873935d](https://github.com/coreweave/terraform-provider-coreweave/commit/873935dae8e1c973f89156cb77bd157ae26454cb))
* **fix:** Broken doc URLs and minor documentation linting ([#326](https://github.com/coreweave/terraform-provider-coreweave/issues/326)) ([ec71cdf](https://github.com/coreweave/terraform-provider-coreweave/commit/ec71cdf2b4ced8b47cba338e37d6ddb6771256ed))
* **networking_vpc:** scope host_prefix /18 requirement to SUNK ([#328](https://github.com/coreweave/terraform-provider-coreweave/issues/328)) ([8e2a6da](https://github.com/coreweave/terraform-provider-coreweave/commit/8e2a6daea4ad043714c40e73c3394c121cbc8998))

## [0.15.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.14.0...v0.15.0) (2026-06-25)


### Features

* **inference:** accept full semver versions for deployment runtime ([#329](https://github.com/coreweave/terraform-provider-coreweave/issues/329)) ([a9d1221](https://github.com/coreweave/terraform-provider-coreweave/commit/a9d1221595847e2f04ab8fd5131a1c9aaacf4c39))

## [0.14.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.13.0...v0.14.0) (2026-06-22)


### Features

* **inference:** Add inference deployment, gateway, and capacity claim   resources ([#279](https://github.com/coreweave/terraform-provider-coreweave/issues/279)) ([b134474](https://github.com/coreweave/terraform-provider-coreweave/commit/b134474209275013a82e98561a7066eab316fe0f))
* **inference:** invalidate CAPACITY_TYPE_SERVERLESS, add superseding CAPACITY_TYPE_MANAGED ([#321](https://github.com/coreweave/terraform-provider-coreweave/issues/321)) ([7d4534a](https://github.com/coreweave/terraform-provider-coreweave/commit/7d4534a60ec94c1e2baba0d717fdf4218c30d03f))
* **object_storage:** add acceptance sweeper and deprecate lifecycle rule.prefix ([#313](https://github.com/coreweave/terraform-provider-coreweave/issues/313)) ([b906619](https://github.com/coreweave/terraform-provider-coreweave/commit/b9066193886c1e54ec9ab06a3c00f98361a4ce2b))

## [0.13.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.12.0...v0.13.0) (2026-04-02)


### Features

* **deps:** update aws-sdk-go-v2 monorepo ([#204](https://github.com/coreweave/terraform-provider-coreweave/issues/204)) ([56bba7c](https://github.com/coreweave/terraform-provider-coreweave/commit/56bba7c543a6fe18d2c7f066766dfebf94ceb42a))


### Bug Fixes

* **cks:** only populate changed fields in cluster update requests ([#295](https://github.com/coreweave/terraform-provider-coreweave/issues/295)) ([2120413](https://github.com/coreweave/terraform-provider-coreweave/commit/2120413717366c862b276834792fb9c0907004f7))

## [0.12.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.11.0...v0.12.0) (2026-03-12)


### Features

* **cks:** additional server SANs ([#282](https://github.com/coreweave/terraform-provider-coreweave/issues/282)) ([a67d8fe](https://github.com/coreweave/terraform-provider-coreweave/commit/a67d8fe502e5390fc4a14fbf7301fe0dba747a6a))
* **cks:** order internal LB prefix names ([#283](https://github.com/coreweave/terraform-provider-coreweave/issues/283)) ([4010122](https://github.com/coreweave/terraform-provider-coreweave/commit/4010122e45df3b41138f6e1baab6c834d6d5eb21))

## [0.11.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.10.1...v0.11.0) (2026-02-12)


### Features

* **cks:** ✨  v6 fields for dual stack ([#240](https://github.com/coreweave/terraform-provider-coreweave/issues/240)) ([aba054e](https://github.com/coreweave/terraform-provider-coreweave/commit/aba054e8076757179d2ccd5ad9ce992ec67cedc6))


### Bug Fixes

* Update all docs to use new URLs ([#238](https://github.com/coreweave/terraform-provider-coreweave/issues/238)) ([cd42d86](https://github.com/coreweave/terraform-provider-coreweave/commit/cd42d86045664ecca567d4f1a5484c3d7c1f4678))

## [0.10.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.10.0...v0.10.1) (2026-02-02)


### Bug Fixes

* **networking:** remove ValidateConfig from VPC resource to allow plans with unknowns at config-time ([#233](https://github.com/coreweave/terraform-provider-coreweave/issues/233)) ([cc98481](https://github.com/coreweave/terraform-provider-coreweave/commit/cc9848125aadc310876c10c4942d4d7de68110ba))

## [0.10.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.9.0...v0.10.0) (2026-01-29)


### Features

* **networking:** support new host_prefixes field, deprecate host_prefix field ([#223](https://github.com/coreweave/terraform-provider-coreweave/issues/223)) ([93f6589](https://github.com/coreweave/terraform-provider-coreweave/commit/93f65897e5273d5aa6aa75af626b414d535e05ee))


### Bug Fixes

* **deps:** update module buf.build/gen/go/coreweave/networking/protocolbuffers/go ( v1.36.2-20250310211902-b930cb89bad3.1 → v1.36.11-20260121155637-a637e7777165.1 ) ([cf74ac2](https://github.com/coreweave/terraform-provider-coreweave/commit/cf74ac236407312b707930cc0b11decce6cf067c))


### Dependency Updates

* bump buf.build/gen/go/coreweave/cwobject/connectrpc/go ([#186](https://github.com/coreweave/terraform-provider-coreweave/issues/186)) ([b4f3683](https://github.com/coreweave/terraform-provider-coreweave/commit/b4f368333d90a0dc26875b773a28377d759eb98f))
* bump github.com/aws/smithy-go from 1.22.5 to 1.24.0 ([#182](https://github.com/coreweave/terraform-provider-coreweave/issues/182)) ([7dd8ec5](https://github.com/coreweave/terraform-provider-coreweave/commit/7dd8ec5ca126b3bfc9a1ea418ef703e386b1e732))
* bump github.com/hashicorp/terraform-plugin-sdk/v2 ([#127](https://github.com/coreweave/terraform-provider-coreweave/issues/127)) ([a542ab3](https://github.com/coreweave/terraform-provider-coreweave/commit/a542ab3af5ad7b26e183c65aec34d80e74f9f6a1))
* bump Go to 1.25.5 ([#163](https://github.com/coreweave/terraform-provider-coreweave/issues/163)) ([c2dd23c](https://github.com/coreweave/terraform-provider-coreweave/commit/c2dd23c77fdffc39f92984537e44b472c42b5f61))

## [0.9.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.8.1...v0.9.0) (2026-01-13)


### Features

* **ckscluster:** support node_port_range update operations ([#171](https://github.com/coreweave/terraform-provider-coreweave/issues/171)) ([39b2679](https://github.com/coreweave/terraform-provider-coreweave/commit/39b2679d8631ba121886c73a327a72c92a1077bb))

## [0.8.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.8.0...v0.8.1) (2026-01-09)


### Bug Fixes

* Set the user-agent header ([6c63d87](https://github.com/coreweave/terraform-provider-coreweave/commit/6c63d87691112bd024c4e6b2f4739b97e2bfc56c))


### Documentation

* Escape special characters ([#169](https://github.com/coreweave/terraform-provider-coreweave/issues/169)) ([1a031f5](https://github.com/coreweave/terraform-provider-coreweave/commit/1a031f533ea2d354da1a8e934b21585e4c5560f4))
* expand description strings with cross-links for all resources ([#166](https://github.com/coreweave/terraform-provider-coreweave/issues/166)) ([d66b019](https://github.com/coreweave/terraform-provider-coreweave/commit/d66b019b9acffc96c323f9237590572a178ad62b))

## [0.8.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.7.1...v0.8.0) (2025-12-26)


### Features

* **object_storage:** add settings resource, which can configure audit_logging ([#164](https://github.com/coreweave/terraform-provider-coreweave/issues/164)) ([3333933](https://github.com/coreweave/terraform-provider-coreweave/commit/3333933b98323dd40c637473d3312a4a72b77790))

## [0.7.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.7.0...v0.7.1) (2025-11-14)


### Bug Fixes

* debug request/response data for every request ([#157](https://github.com/coreweave/terraform-provider-coreweave/issues/157)) ([bae7da5](https://github.com/coreweave/terraform-provider-coreweave/commit/bae7da5d9a8dabc4b67fcf82f9f392c4a2a38712))
* s3 lifecycle noncurrent version transitions are not applied ([#161](https://github.com/coreweave/terraform-provider-coreweave/issues/161)) ([5ca2088](https://github.com/coreweave/terraform-provider-coreweave/commit/5ca20883a8271fb239c0fda2ab2f2627dab09c22))
* use prototext to format debug payloads ([#159](https://github.com/coreweave/terraform-provider-coreweave/issues/159)) ([af811f6](https://github.com/coreweave/terraform-provider-coreweave/commit/af811f679002a82a7bbaf5458d6aa276d26e399e))

## [0.7.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.6.0...v0.7.0) (2025-10-31)


### Features

* **ckscluster:** add support for node port range on cks cluster crea… ([#146](https://github.com/coreweave/terraform-provider-coreweave/issues/146)) ([090ab6b](https://github.com/coreweave/terraform-provider-coreweave/commit/090ab6b8887228ceaf2260eab7010cfe50e02872))
* **storage:** implement lifecycle transitions ([#148](https://github.com/coreweave/terraform-provider-coreweave/issues/148)) ([26b9508](https://github.com/coreweave/terraform-provider-coreweave/commit/26b9508258121eab6b4247e626dff4ca050b0b70))


### Bug Fixes

* propagate ConnectRPC error messages to user ([#154](https://github.com/coreweave/terraform-provider-coreweave/issues/154)) ([2557027](https://github.com/coreweave/terraform-provider-coreweave/commit/2557027e1f7c0f8736e71d0c9627a28287f05417))

## [0.6.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.5.2...v0.6.0) (2025-10-24)


### Features

* **ckscluster:** new field shared_storage_cluster_id ([#151](https://github.com/coreweave/terraform-provider-coreweave/issues/151)) ([ae3c9a9](https://github.com/coreweave/terraform-provider-coreweave/commit/ae3c9a91574581f45f69f6181decedceb9a57d2d))

## [0.5.2](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.5.1...v0.5.2) (2025-10-16)


### Bug Fixes

* **storage:** ignore unset noncurrent lifecycle rules ([#145](https://github.com/coreweave/terraform-provider-coreweave/issues/145)) ([1f44aff](https://github.com/coreweave/terraform-provider-coreweave/commit/1f44aff438a1fed06493b36f718da5a28efbe634))

## [0.5.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.5.0...v0.5.1) (2025-10-09)


### Bug Fixes

* bump connectrpc to 1.19.1 ([#136](https://github.com/coreweave/terraform-provider-coreweave/issues/136)) ([889f63c](https://github.com/coreweave/terraform-provider-coreweave/commit/889f63c2a24ea191c39cdea5959098d48f5684ca))

## [0.5.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.4.0...v0.5.0) (2025-10-09)


### Features

* **cks:** add support for new admin_group_binding oidc field on cks api ([#133](https://github.com/coreweave/terraform-provider-coreweave/issues/133)) ([1171e8c](https://github.com/coreweave/terraform-provider-coreweave/commit/1171e8c4b682f205aaec2325c2400c411423dbf7))

## [0.4.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.3.0...v0.4.0) (2025-09-23)


### Features

* add service_account_oidc_issuer_url attribute to cks_cluster ([#122](https://github.com/coreweave/terraform-provider-coreweave/issues/122)) ([449b011](https://github.com/coreweave/terraform-provider-coreweave/commit/449b0111bb6a06648aaebf1aa7bc7be220eb1cf1))


### Bug Fixes

* improve error message when importing non-existent policy ([#120](https://github.com/coreweave/terraform-provider-coreweave/issues/120)) ([229d6e7](https://github.com/coreweave/terraform-provider-coreweave/commit/229d6e75541a0d2ca30456183c27fbf6536f7ed4))


### Tests

* update acceptance test tf versions to 1.12/1.13 ([#124](https://github.com/coreweave/terraform-provider-coreweave/issues/124)) ([da6a158](https://github.com/coreweave/terraform-provider-coreweave/commit/da6a1588026a9b879be4a57883e41763acf114a4))

## [0.3.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.10...v0.3.0) (2025-08-06)


### Features

* add object storage resources ([#118](https://github.com/coreweave/terraform-provider-coreweave/issues/118)) ([0cbed51](https://github.com/coreweave/terraform-provider-coreweave/commit/0cbed51b417555783568c922181e830aaf28fc2a))

## [0.2.10](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.9...v0.2.10) (2025-07-30)


### Bug Fixes

* add user-agent header with terraform & provider version ([#117](https://github.com/coreweave/terraform-provider-coreweave/issues/117)) ([1b803c0](https://github.com/coreweave/terraform-provider-coreweave/commit/1b803c0ed7a9e0ab208840e6a416f929bd69547b))
* state handling bugs for vpc.dhcp & cluster.oidc ([#114](https://github.com/coreweave/terraform-provider-coreweave/issues/114)) ([400587f](https://github.com/coreweave/terraform-provider-coreweave/commit/400587f46bbcfbb8f57dffe5895fba63bdc4d341))

## [0.2.9](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.8...v0.2.9) (2025-06-05)


### Bug Fixes

* retry deadline exceeded errors ([#110](https://github.com/coreweave/terraform-provider-coreweave/issues/110)) ([5bf6099](https://github.com/coreweave/terraform-provider-coreweave/commit/5bf60995b47c2d978e740250b4110cca90cf1ee1))

## [0.2.8](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.7...v0.2.8) (2025-06-03)


### Bug Fixes

* set intermediate state before continuing to poll ([#108](https://github.com/coreweave/terraform-provider-coreweave/issues/108)) ([a00a91e](https://github.com/coreweave/terraform-provider-coreweave/commit/a00a91e2061572cee96e210af40da791fa5ff6cb))

## [0.2.7](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.6...v0.2.7) (2025-06-02)


### Bug Fixes

* update retry policy to allow context.DeadlineExceeded errors ([#106](https://github.com/coreweave/terraform-provider-coreweave/issues/106)) ([be3f77a](https://github.com/coreweave/terraform-provider-coreweave/commit/be3f77aca1b1a934370ab3bb117e627448b2ea81))

## [0.2.6](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.5...v0.2.6) (2025-05-29)


### Bug Fixes

* add retryable-http client ([#104](https://github.com/coreweave/terraform-provider-coreweave/issues/104)) ([e208d97](https://github.com/coreweave/terraform-provider-coreweave/commit/e208d9711b5f0ec06d6cabccbf664c2a9cfb660e))

## [0.2.5](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.4...v0.2.5) (2025-05-28)


### Bug Fixes

* set http.ProxyFromEnvironment in client transport ([#102](https://github.com/coreweave/terraform-provider-coreweave/issues/102)) ([ae63d8b](https://github.com/coreweave/terraform-provider-coreweave/commit/ae63d8b70221e23353023b35718534d581582a33))

## [0.2.4](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.3...v0.2.4) (2025-04-25)


### Documentation

* update vpc resource example ([#100](https://github.com/coreweave/terraform-provider-coreweave/issues/100)) ([cfd65cb](https://github.com/coreweave/terraform-provider-coreweave/commit/cfd65cbabcdd369b249010616ecd165ac98e2ee4))

## [0.2.3](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.2...v0.2.3) (2025-03-17)


### Bug Fixes

* increase cks_cluster resource timeout to 45 minutes ([#97](https://github.com/coreweave/terraform-provider-coreweave/issues/97)) ([60782de](https://github.com/coreweave/terraform-provider-coreweave/commit/60782deec663f45b1e851581a5ffc822d30132ed))

## [0.2.2](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.1...v0.2.2) (2025-03-11)


### Bug Fixes

* update clients, handle cluster creation failures ([#90](https://github.com/coreweave/terraform-provider-coreweave/issues/90)) ([ee5123f](https://github.com/coreweave/terraform-provider-coreweave/commit/ee5123fa369ba5f0d195e6e563c06771d92a5d07))

## [0.2.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.2.0...v0.2.1) (2025-03-10)


### Documentation

* add cluster and vpc data source examples ([#87](https://github.com/coreweave/terraform-provider-coreweave/issues/87)) ([5d3079e](https://github.com/coreweave/terraform-provider-coreweave/commit/5d3079e2a1096dd49ec3cc4b3902298a10c0da18))

## [0.2.0](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.8...v0.2.0) (2025-03-10)


### Features

* add coreweave_cks_cluster data source ([#80](https://github.com/coreweave/terraform-provider-coreweave/issues/80)) ([da2e2fc](https://github.com/coreweave/terraform-provider-coreweave/commit/da2e2fcf7b8c16628f23799ca82f3516bee1bfd8))
* add coreweave_networking_vpc data source ([#82](https://github.com/coreweave/terraform-provider-coreweave/issues/82)) ([256e094](https://github.com/coreweave/terraform-provider-coreweave/commit/256e094e0e7fe48b46bf4d9c72f062f87970f4a1))

## [0.1.8](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.7...v0.1.8) (2025-02-28)


### Bug Fixes

* add api_server_endpoint field to cluster resource, handle not found errors correctly ([#77](https://github.com/coreweave/terraform-provider-coreweave/issues/77)) ([e2d7b84](https://github.com/coreweave/terraform-provider-coreweave/commit/e2d7b84d2ed0b8d6494d7464cbf75e50aa53fa0a))
* **docs:** add import syntax ([#73](https://github.com/coreweave/terraform-provider-coreweave/issues/73)) ([f2c9633](https://github.com/coreweave/terraform-provider-coreweave/commit/f2c9633db92ad9257c3824e10a26be97354f1b55))

## [0.1.7](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.6...v0.1.7) (2025-02-21)


### Bug Fixes

* handle resource already exists error ([#69](https://github.com/coreweave/terraform-provider-coreweave/issues/69)) ([a07f3ff](https://github.com/coreweave/terraform-provider-coreweave/commit/a07f3ffc09bbd896342373f98f95b27ff6e4f925))
* provider token initialization, update docs ([#67](https://github.com/coreweave/terraform-provider-coreweave/issues/67)) ([f7995b0](https://github.com/coreweave/terraform-provider-coreweave/commit/f7995b0d0a67042d63bd238ba9acd9ac57f8acec))

## [0.1.6](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.5...v0.1.6) (2025-02-21)


### Bug Fixes

* do not update terraform-registry-manifest on release ([#65](https://github.com/coreweave/terraform-provider-coreweave/issues/65)) ([f307091](https://github.com/coreweave/terraform-provider-coreweave/commit/f3070916d4eb7c823110b572bbc20c3df4d75a2f))

## [0.1.5](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.4...v0.1.5) (2025-02-20)


### Bug Fixes

* update terraform provider with latest vpc api schema changes ([#58](https://github.com/coreweave/terraform-provider-coreweave/issues/58)) ([2e4a8b2](https://github.com/coreweave/terraform-provider-coreweave/commit/2e4a8b2cbe6f1784c719b46526392ee6f94ace75))

## [0.1.4](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.3...v0.1.4) (2025-02-05)


### Bug Fixes

* update cks client ([#50](https://github.com/coreweave/terraform-provider-coreweave/issues/50)) ([e18fbd7](https://github.com/coreweave/terraform-provider-coreweave/commit/e18fbd72867b25759e64cc442d30cef55b4e6d0b))

## [0.1.3](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.2...v0.1.3) (2025-01-31)


### Bug Fixes

* only parse first line of commit message ([#47](https://github.com/coreweave/terraform-provider-coreweave/issues/47)) ([5448b94](https://github.com/coreweave/terraform-provider-coreweave/commit/5448b94541ea4c3c812ea7501426d577c63bc451))
* proper release job permissions ([#48](https://github.com/coreweave/terraform-provider-coreweave/issues/48)) ([4e1a431](https://github.com/coreweave/terraform-provider-coreweave/commit/4e1a4313cc073ad8dd5dc920addc587b45785ee2))

## [0.1.2](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.1...v0.1.2) (2025-01-31)


### Bug Fixes

* update tagging logic to ignore PR numbers in commit message ([#45](https://github.com/coreweave/terraform-provider-coreweave/issues/45)) ([5a3b276](https://github.com/coreweave/terraform-provider-coreweave/commit/5a3b2764bd519eb061df8346bbbb9d67d675cb0d))

## [0.1.1](https://github.com/coreweave/terraform-provider-coreweave/compare/v0.1.0...v0.1.1) (2025-01-31)


### Bug Fixes

* handle quota failure errors ([#30](https://github.com/coreweave/terraform-provider-coreweave/issues/30)) ([d575fef](https://github.com/coreweave/terraform-provider-coreweave/commit/d575fef833bef80b1d797b1359657b520054d929))
* update api clients ([#40](https://github.com/coreweave/terraform-provider-coreweave/issues/40)) ([f3aced3](https://github.com/coreweave/terraform-provider-coreweave/commit/f3aced3d2d78155e3b93e5b8c8376d8ae88bb78e))

## 0.1.0 (2025-01-14)


### Bug Fixes

* add auto-tagging job ([6cceb9b](https://github.com/coreweave/terraform-provider-coreweave/commit/6cceb9be9d66c2b476bd12f6de1d75fb16f899f5))
* add release-please manifest, set initial version to v0.1.0 ([6425edd](https://github.com/coreweave/terraform-provider-coreweave/commit/6425edd3186b72f2302d79a78713221cd8d1cb2c))
* checkout repo in release-please workflow ([994ac8d](https://github.com/coreweave/terraform-provider-coreweave/commit/994ac8d859d5a07829f6f5c2b122f9bdebfd7ff6))
* only run tests on PRs ([5289fb8](https://github.com/coreweave/terraform-provider-coreweave/commit/5289fb8144ac0cfb465be2c08a8fbcaee5371944))
* release-please action ([59f0400](https://github.com/coreweave/terraform-provider-coreweave/commit/59f04000b9af4a45aa4e4035743f034d7af1eea3))
* setup release-please, add license ([fafb773](https://github.com/coreweave/terraform-provider-coreweave/commit/fafb773f50c523c4e10b1ee31d81f14a643f7990))
* specify release-please config file ([b0e9ab8](https://github.com/coreweave/terraform-provider-coreweave/commit/b0e9ab879f828a1cbb9cdaa3b8808637795c6e13))
* upgrade release-please action ([a3387a4](https://github.com/coreweave/terraform-provider-coreweave/commit/a3387a4471484a292839e893101574de485076e7))
