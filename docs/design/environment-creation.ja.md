# Environment作成と変更できない構成

日本語 | [English](environment-creation.md)

`haco open`は最後に開いたEnvironmentを再開し、停止中なら起動します。
Environmentが0件なら既定Imageから作成します。Repositoryが0件でも空のWorkspaceで
開始できます。`haco open --new [IMAGE]`は常に新規作成し、`haco create IMAGE`は
停止状態で作成するだけです。`--name`を省略すると名前を生成します。

## 作成元の選択

共通の作成サービスが次の優先順位で選択します。

1. `--snapshot SNAPSHOT`：保存済みImage・Workspace・OCIデータ・構成を使います。
   現在のRepository登録や既定Imageは使いません。
2. 位置引数`IMAGE`：指定Imageを使います。既定設定は変更しません。
3. どちらもない場合：設定済み既定Imageを使います。

Snapshotと明示Image・Volumeの併用は拒否します。`create`はImage必須です。
両コマンドは共通のEnvironmentライフサイクルを使い、`open`のみ起動・接続を続けます。
`--client none`でクライアント起動を省略でき、その場合は`--json`も指定できます。

`haco image default`で確認し、`haco image default IMAGE`で存在確認後に変更します。
Host初回セットアップは管理対象のOpenSSH Baseを準備し、未設定の場合のみ既定にします。
保護されたEnvironment JSON catalogに`default_image`と`last_opened`を保存します。
新しいresource種別ではなく参照設定です。既存EnvironmentのImageは変わりません。


`haco env create --workspace PATH NAME`では、`--base IMAGE`があれば既定値を
読まずに指定したBaseを使います。省略時はCLIが既定Imageを確認してから作成を要求します。
設定を読めない場合や指定先が無効・削除済みの場合は作成を中止します。
未設定の場合だけプロバイダーの既定値（Incusでは`haco/ubuntu-26.04`）を使います。

Hostに作業先`/work`とImage`my-tools`がある場合の例です。

```bash
haco image default
haco image default my-tools
haco env create --workspace /work dev
haco image default haco/ubuntu-26.04
```

最後の行は組み込みの素のImageに戻す操作です。セットアップ時のSSH対応Imageに戻す場合は、
最初のコマンドで確認した名前を指定します。この設定は`haco open --new`と共通です。

Catalog version 17で参照と所有フィールドを追加します。Version 16からの更新では
既存Environmentのデータ寿命を変更しません。既定Imageが未設定の既存環境では
setupまたは`haco image default IMAGE`を実行します。旧バイナリは新catalogを拒否し、
新フィールドを失う書き戻しを防ぎます。

## 初期Imageの準備

通常のtrusted Hostとツールの準備後、そのHost内で通常の`haco base build` CLIを使い、
同梱の`ubuntu-26.04-openssh`レシピをbuildします。既存のnested Packer workerがImageを
書き出し、controllerの共通archive import・公開・後始末を使います。Physical Hostで
HCLを実行しません。build時の取得はtrusted Hostの通常通信を使い、Environmentの
Policy ruleやdefault denyを変更しません。初回buildには通信・容量と、既存の15分の
setup期限内に収まる時間が必要です。明示的なPacker buildの既定時間上限は変更しません。

通常Environmentの起動前からImageに`sshd`が含まれるため、初回SSH setupでのpackage取得は
不要です。他の同梱ツールは既存の[管理OCI要件](persistent-oci-store.md)を維持します。
生の`haco/ubuntu-*`取得元や明示した独自Imageの動作は変わりません。旧raw Imageを含む
既存の既定設定は保持します。既定変更によって既存Environmentの固定revisionは更新しません。

controller rootの`initial-image/`配下にある非公開receiptへHost実体・同梱レシピdigest・
ランダムな操作ID・Image名・結果を保存します。名前は`ubuntu-26.04-ssh-<operation>`とし、
16進32桁の操作ID全体を保持します。adapterの接頭辞`hacocoon-base-`を付けたnative aliasは
63 bytesで、[Incusの64 bytes上限](https://github.com/lxc/incus/blob/v7.0.2/shared/validate/validate.go)に収まります。
共通のレシピ名を上書きしません。ready結果、immutable revision、共通処理の後始末、
native Image検査の一致を確認した場合だけ受理します。既定値の書込みは原子的で、
build中に利用者が選んだ設定を保持します。公開を確認したreceiptは設定保存失敗後や
build用Hostの再作成後も再利用できます。不明・失敗・改変・置換された結果から自動で
再buildしません。receiptに子プロセスの出力や認証情報は含めません。準備失敗時は固定の
診断分類、数値の終了コード・出力量、打切りの真偽値、および検証できたビルド段階・状態
だけを保持します。既存のコントローラーによるセットアップ ERROR も同じ限定した項目を
記録します。[ログ仕様](../reference/logging.ja.md#hostコマンドエラー時間)を参照してください。
観測の追加は再実行の許可にはなりません。

取消は同じ所有Host内の、記録済みtransient unitだけを対象にします。
`systemctl show`の機械可読なload state・description・transient identityを確認してから
停止します。上流の[プロパティ仕様](https://www.freedesktop.org/software/systemd/man/latest/org.freedesktop.systemd1.html)と
[systemctl show](https://www.freedesktop.org/software/systemd/man/latest/systemctl.html)を参照してください。
buildの実行時間はsetup残期限から60秒を控除します。取消後の後始末と結果回収は、
呼出元の期限を超えて最大60秒続く場合があります。外側unitはCLIによる既存の
Packer worker取消に45秒を与えます。
controllerや結果pipeの消失は復旧が必要な状態であり、workerや公開結果が消えた証拠にはしません。

### 初期Imageの復旧

`default_image_build`が失敗したら、`haco doctor`とcontroller journalの該当setup要求を
確認します。controllerへ接続できる管理端末で次を実行します。

```bash
haco image list --all --json
haco image inspect IMAGE
```

`IMAGE`は該当操作の正確な名前に置き換えます。setup失敗でWindowsの通常Host入口が
使えない場合、`wsl -d Hacocoon -- haco image list --all --json`で専用Physical Hostから
同じcontroller経由の読取りを実行できます。自動再実行を強制するために所有記録をコピー・削除しません。

管理者は初期化の非公開receipt（既定では`/var/lib/hacocoon/initial-image/result.json`）を、
正確な[Packer receiptと保持されたimport builder](packer-base-builds.ja.md#失敗と復旧)に照合します。
次のbuild前に、記録されたworkerとimport結果を確認してください。公開と後始末が完了した
Imageなら`haco image default IMAGE`で選択し、`haco setup`を再実行します。
利用できるImageがなければ、既存のtrusted HostのPacker復旧手順で保持された操作を解消し、
新しい名前を明示してbuild・選択します。自動rollback、推測による削除、Policy緩和は行いません。
判断理由は[ADR 0116](../adr/0116-initial-development-image.ja.md)を参照してください。

## Workspaceの所有とVolume

自動Workspaceは登録Repositoryの独立コピーを持ち、各remote default branchから
開始します。登録変更は今後の作成にのみ反映します。以後のbranch状態はGitが管理します。
EnvironmentはImage・Workspace identity・所有関係・任意のVolume名を固定します。

`haco volume create NAME`は空データ、`--container ENV`は現在のWorkspaceの独立コピーを
作成します。`open --new --volume NAME`または`create IMAGE --volume NAME`で選択し、
通常Workspaceは別に作りません。配置先は`/workspace`で、複数repositoryの相対配置は
維持します。停止中も含め排他的leaseで二重利用を拒否し、作成後の接続変更は提供しません。

`haco env delete ENV`は実行中なら拒否し、`-f`は停止後に削除します。自動Workspaceは
所有Environmentとともに削除します。明示Volumeは保持し、未使用時に`haco volume rm`で
削除します。旧来の明示管理Workspaceは従来の保持期間を維持します。

## 失敗時の境界

新規作成失敗時はprovider instanceの不在を確認してから新規所有データを削除します。
不明な所有関係・削除結果では予約を保持し、復旧が必要と報告します。作成済みEnvironmentは
起動・エディタ失敗でも保持し、`haco open`で再試行できます。壊れた既存Environmentを
自動再作成したりWorkspaceを差し替えたりしません。

細かな進捗state machineは追加せず、所有証跡とresourceの対応を保持します。
[所有原則](../adr/0002-environment-lifecycle-ownership.md)と
[設計判断](../adr/0113-unified-environment-creation.ja.md)を参照してください。

## 名前・実行・再試行

Snapshotは`haco snapshot create --name NAME ENV`で名前を指定できます。Snapshot・
Image・Volumeの同名を拒否します。名前予約のロックでVolume作成との競合を防ぎ、
Image公開はIncusの原子的なalias作成に任せます。

`exec`と`env exec`は起動中Environmentだけで実行し、終了値を返します。`commit ENV IMAGE`
はWorkspace・Volumeを含まないrootfs Imageを作り、元Environmentの状態を変えません。
`image tag SOURCE TARGET`は同じImageへの名前を追加し、既存Environmentのrevisionを変えません。

自動Workspaceの削除失敗時は、削除済みEnvironmentとWorkspaceの所有関係をcatalogの
`owned_workspace_cleanup`に残します。同じ`rm`で再試行でき、完了まで名前・データを再利用しません。
Repositoryの再登録はremote default branchをfetchします。Haco所有の取得材料が壊れている場合、
元Gitメタデータを退避して再取得します。ネットワーク・認証失敗はエラーとして返します。
Collectionは既存provider inventoryの上限253件までで、8件制限はありません。

旧 in-place 復元準備 API と新規 staging 作成経路は削除した。旧カタログの所有関係を失わないため、legacy staging metadata の読み取りと所有者を検証する cleanup のみ移行用として残す。

Snapshot のデータは旧 Repository 登録がなくても開ける。元 source が存在しなければ Git broker 接続は提供しない。open が代わりの source を登録したり、別 Repository の認証権限を付与したりすることはない。
