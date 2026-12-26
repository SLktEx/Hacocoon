# PackerによるBase作成

日本語 | [English](packer-base-builds.md)

状態: 実装済み。従来の通常Env内Packerアダプターをnested Incus方式へ置き換えます。
専用WSL fixtureとfreshなUbuntu hosted CIで実Incus E2Eは成功しました。
TB規模の画像は未検証です。受入対象はamd64です。
実機結果は[受入記録](../status/acceptance-evidence.ja.md#nested-packer)で区別します。

## ツールを含むBaseを作る

通常の `haco setup` 後、trusted `haco-host` で実行します。

```bash
haco image build --name my-tools examples/packer
haco image inspect my-tools
haco open --new my-tools --name dev --client none
haco exec dev my-tool
```

`--name`は新規公開するIncus Imageの名前です。半角の英小文字・数字・ドット・ハイフンを
50文字まで使え、先頭と末尾は英小文字または数字にします。worker起動前に検証します。
既存の保存名の参照や所有資源の削除は維持します。
詳細は[公開名の制約](base-images-and-custom-environments.md#publication-names)を参照してください。

ツールは `hello-from-packer` を返します。オプションはディレクトリの前に置きます。
[サンプル](../../examples/packer/base.pkr.hcl)は標準HCL2、実
[Incus plugin v1.0.5](https://github.com/bketelsen/packer-plugin-incus/tree/v1.0.5)、
外部 `setup.sh` を使います。shellの標準属性`remote_folder`は`/root`とし、
起動時の`/tmp` mount／初期化との競合を避けます。Packerは1.16.0、pluginは `= 1.0.5` に固定します。
`image`、`output_image`、`container_name`、`launch_config`、
`publish_properties` はこのupstream版の契約です。

Packer本体、plugin、`shell-local`、local post-processorは通常のPackerの意味で
trusted `haco-host` 上で動きます。HCLとpluginは信頼済みビルドコードです。
provisionerの対象は別のnested Incus instanceです。そこにも通常Envにも、
Physical HostのIncus socket、管理状態、再利用可能な認証情報は渡しません。
Physical HostはHCL評価やplugin実行を行いません。

## 依存ツールと入力ファイル

標準Host setupがSHA-256固定のamd64/arm64 Packerを導入します。
同じ認証情報を引き継がないHost依存ツールの取得経路で、公式の
[Incus plugin 1.0.5](https://github.com/bketelsen/packer-plugin-incus/releases/tag/v1.0.5)
も取得します。ZIPと、その中の決められた通常実行ファイル1個をそれぞれ固定SHA-256で
検証します。ZIPは32 MiB以下、実行ファイルはCPU構成ごとの固定サイズです。
検証済みファイルをroot所有の `0700` seedディレクトリ内へ、単一linkの `0500`
ファイルとして保存します。再setupでは同じファイルを検証して再利用します。
所有者不一致、書込み権限の異常、link、破損があれば既存状態を上書きせず拒否します。

各buildは祖先とファイルをlink追跡しないdescriptorで開き、seedを再検証してから
そのoperation専用の一時領域へ `0700` のファイルを排他的に作成してコピーします。
通常の `init` の直前に、そのコピーと固定source `github.com/bketelsen/incus` を指定して
Packerの [`plugins install --path`](https://github.com/hashicorp/packer/blob/v1.16.0/command/plugins_install.go)
を実行します。このコマンドは検証済みpluginの `describe` を実行し、そのoperation専用の
`PACKER_PLUGIN_PATH` 内へ必要なchecksumを作ります。外部への版検索は行いません。
seedディレクトリを共有の書込み可能なplugin検索pathにはしません。hardlinkは使わず、
build清掃はそのoperation専用のコピーと導入先だけを削除します。

通常の `fmt -> init -> validate` とtemplateのplugin要件は維持します。
Packerの[通常init](https://github.com/hashicorp/packer/blob/v1.16.0/command/init.go)は
要件を満たす検証済みローカルpluginがあればGitHubでの版検索を省きます。
他のplugin sourceや版制約は通常のPacker解決を続け、失敗する場合もあります。
1.0.5の導入は9999.0.0の要求を満たしません。GitHub token、Hostの認証情報、
引き継いだproxy設定、他の導入済みpluginはコピーしません。ローカル導入には既存の
管理コマンド120秒上限とworker取消を使い、通常Packer stageの期限は変更しません。

seedを持たない旧Hostでは `init` で拒否し、次の明示的な新buildの前に通常の
`haco setup` が必要だという固定文言を非公開execution診断へ残します。
不正・破損seedも拒否し、worker側の外部downloadへ切り替えません。
失敗・不確定な初期化receiptを再実行しない既存契約は維持します。
この変更が除くのは既知pluginの繰り返しの版検索です。依存取得に関する全通信障害を
解消するものではなく、過去の分類できなかった初期化失敗の原因も確定しません。

IncusはPhysical Hostと共通の署名検証付きLTS installerをHost内で実行します。
対象は7.0.x、最低7.0.1で、通常のpatch更新を追い、新しい系列から自動降格しません。
所有者不明・非互換のnested storageは削除せず拒否します。
Pythonやpackage管理、IncusはHost側の依存で、ビルド対象Baseの前提ではありません。

nested daemonはHost内だけで待ち受け、Host自身の `/var/lib/incus` を使います。
所有属性付きdir pool `haco-packer` とNAT bridge `haco-packer0` を再利用します。
既存の `security.nesting=true` を使い、privileged化やPhysical Hostマウントは追加しません。
新規Hostでは初回起動前に設定し、Incusのnesting用mountとAppArmor namespaceを初期化します。
起動後の設定変更だけではこの準備を完了できません。
Host setupはnestedネットワーク用の`nftables`も導入します。build専用profileは`security.idmap.size=65536`を設定し、非特権のnested instanceへ渡すUID/GID範囲を限定します。
既存archive importに合わせimage圧縮は `none` です。
buildごとにランダムID、所有属性、独立image/profileを持つ専用projectを作ります。

CLIは通常ファイル128個・合計512 KiBまでを複製します。直下の `.pkr.hcl` が必要です。
隠し項目を除外し、不正path、link、特殊ファイル、上限超過を拒否します。
スクリプトは信頼済みHostで動くため、認証情報をcontextへ入れないでください。
Linux／WSLから利用します。

templateには `HACO_PACKER_BUILD_ID` を渡します。出力imageの
`user.hacocoon.packer-build` 属性へこの値を書き込み、一致する非公開container imageを
1個だけ生成します。変数と `auto.pkrvars.hcl` は通常のPacker仕様です。
元imageはHCLで選びます。`--from` と `--builder` はJSON定義専用です。

画像サイズと操作全体の固定上限は既定ではありません。`--max-image-size 2TiB` で任意の上限を設けられ、`--max-image-size unlimited` は既定動作を明示します。`haco image import` も同じ指定に対応します。明示上限はexport、転送、controller検証に適用します。整数のファイルoffset表現とfilesystem／storageの容量制約は残ります。転送メモリは一定で、画像全体を読み込みません。import Envのroot disk quotaは実artifactの2倍（最低64 GiB）とし、Coreの有限quota表現を超える場合だけ既存のdisk unlimitedを使います。CPU・メモリ・PID予算は有限のままです。容量不足は既存の失敗・復旧処理へ戻します。TB規模の実画像の所要時間・ディスク使用量は未検証です。

## artifactと公開

`fmt -> init -> validate -> build` はHost内の時間制限付きsystemd service/cgroupで動きます。
project所有者と完全なimage fingerprintを確認し、native unified container imageをexportして、
サイズ・SHA-256・CPU architectureを記録します。終了コードだけで成功を判定せず、
instance不在を確認してから専用project内の正確なimage、project、一時contextを削除します。

CLIが既存の上限付き `base.import` streamでartifactを送ります。controllerは操作ID、
hash、size、ローカルCPUを確認し、全入力の受信、archive検証、所有管理、
resource limit、既存Base import／公開ライフサイクルを再利用します。
import用の通常一時EnvはPacker実行場所ではありません。

immutable revisionとaliasの契約を維持します。再buildしても既存Envは元revisionを保持し、
新規Envだけが新revisionを選びます。JSON定義は別経路のままです。
[Base import](base-images-and-custom-environments.md#import-a-container-image-archive)を参照してください。

既存native Packer試験は通常setupが用意したseedを確認してから、通常CLIでbuildと
再buildを行います。それぞれのoperationのpluginディレクトリが削除された後にも、
同じseedのidentityとhashを照合します。存在しない版を要求する既存の反例では、引き続き
`init` での失敗と公開済みBaseの保持が必要です。filesystem回帰では別に、欠落、link、
所有者不一致、過大、破損を拒否し、1つの専用コピーを変更してもseedと他buildのコピーが
変わらないことを確認します。対応する実機runが完了するまではnative受入済みとはしません。

## 失敗と復旧

`/var/lib/hacocoon-packer/builds/<build-id>/receipt.json` に、正確なnested project、
Base名、image fingerprint、artifact hash/size、段階、controller側の `build-<build-id>` を永続記録します。
公開するnative imageにもbuilder名を記録し、import完了後の応答喪失でも
`haco image list --all --json` の `build_environment` と照合できます。これは診断情報であり、
削除の所有権確認は既存のfingerprintとimmutable build-instance identityで行います。
`--json` は状態と保持identityを返します。source・子process出力・認証情報を
controllerのログには入れません。

既存の import 記録の保存時に、固定の `import_step` も記録します。importer 呼出前は
`request`、検証済みの ready 応答を受けた後は `cleanup` です。importer の失敗・不確かな
応答には、既知の型付きエラー／状態コードだけから分類した `import_error` を加え、任意の
エラー文言は保存しません。検証で拒否した後の保存処理や、import・cleanup の追加呼出しは
行いません。request 記録は実行意図であり、controller の受理を証明しません。項目の欠落は
未観測であり、imported 記録だけでは転送ファイルの後始末完了を証明できません。
CI へ公開する上限付きの項目と、読取専用の所有権確認は
[ログ](../reference/logging.ja.md)で定義します。

HCL不正、init／plugin／provisioner失敗、中断、export失敗、nested cleanup失敗では
importを開始しません。変更結果が不明ならreceiptとresourceを復旧必要として保持します。
stream中断やimport応答不明でもartifactとcontroller identityを残し、
自動再試行、alias巻き戻し、名前推測による削除は行いません。

import確認後に正確な操作のartifactとreceiptを削除します。既存archive importと同じく、
完全に公開されたBaseは後続cleanup失敗でも保持し、成功ではなく復旧必要と報告します。
native公開結果が不明なら既存のimage/build証拠を維持します。
応答を失っただけではpointerが動かなかったとは証明できないため、再実行せず証拠を調べます。

Packer各段階とimage exportにwrapperの固定timeoutは設けません。
worker終了時はcgroup内の子processも停止し、CLI中断はその操作のserviceだけを停止要求します。
管理操作・通信停滞・cleanupの待ち時間は有限のままです。CLIの強制終了ではworkerが継続する場合があるため、
正確なreceiptとserviceを確認し、必要ならそのserviceを停止します。永続記録を保持し、推測cleanupはしません。[ADR 0114](../adr/0114-trusted-host-nested-packer.ja.md)がADR 0089を置き換えます。

## オフラインでの自己ビルド受入

既存の実Incus試験 `TestRealIncusPackerBaseBuildE2E` は、配布Base、通常Workspace、
所有OCI Store、ローカルで組み立てたshell imageを再利用し、Hacocoonの実際の
`cmd/haco` をビルドして `internal/core` のテストを実行します。DockerはUID/GID 1000、
ネットワークなし、rootfs・ソース・SDKは読み取り専用で動かします。capabilityと管理socketは
渡さず、出力・cache・一時ファイルだけを別の書き込み先へ置きます。既存のguestコマンド3分、
fixture全体60分の上限は維持します。通常Environmentへ明示的に渡すプロジェクト用ツールであり、
Baseの不足を試験側で補う処理ではありません。

破棄可能なLinux/amd64のIncusホストで既存の実機試験を実行する前に、変更のないcheckoutから
新しい非公開入力ディレクトリを作成します。

```bash
python3 tools/prepare-oci-runtime-fixture.py --project /tmp/haco-project-inputs
export HACO_E2E_SELF_BUILD_ASSETS=/tmp/haco-project-inputs
```

helperはcheckoutの正確なcommitからGit追跡ファイルをarchive化し、`.git` と未追跡ファイルを
含めません。公開Go proxy・checksumサービスから、記録された公開依存だけをvendor化します。
既存Goツールを認証情報のない専用環境で実行し、replace・exclude指定や依存lockの変更を拒否します。
Linux/amd64のGo 1.26.12は公式URLから取得して固定SHA-256を照合します。Hostのhome、Git設定、
認証情報、build cacheは複製しません。link・sparse・特殊ファイル・不正archive pathを拒否し、
各archiveを128 MiB、50,000項目、展開後768 MiBまでに制限します。固定manifestへソースcommitと
3入力のdigestを記録します。実機fixtureは検証済みの単一link通常ファイルだけを専用領域へ複製し、
所有Environment内でも展開前にhashを再確認します。

準備先とguest Workspaceの空き容量は、それぞれ観測時に4 GiB以上必要です。保守的な余裕であり、
容量予約や厳密なdisk quotaではありません。Dockerのこの処理にはCPU 2個、RAM 2 GiB、PID 256の
上限を設けます。実バイナリと実行済みのcoreテスト成功、出力のUID/GID 1000所有を確認し、
バイナリ・テスト記録のhashとテスト件数だけを報告します。既存のEnvironment停止・再開後にも
再ビルドせず同じhash・所有者であることを確認します。guest成果物は既存の正確なEnvironment・Workspace・
Store削除対象です。終了後は指定した入力ディレクトリを削除してください。実機失敗時の所有資源は
既存の診断・後始末手順を維持します。helperや単体試験の成功だけで、実機の自己ビルド、
CLIの切離し実行、Codex推論、人間・AIの引き継ぎが成功したとは扱いません。
