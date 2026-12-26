# PR の検証契約

日本語 | [English](ci-contracts.md)

main 向け PR は4系統の検証 workflow をすべて実行する。path/type filter を置かず、
共有 package、module、依存関係、配布物、client、新しいディレクトリの変更でも
installer 受入が漏れないようにする。否定例を含む同等の検証を備えた依存関係ベースの
選択方式ができるまでは、実行時間より対象漏れの防止を優先する。

実行可能な job 一覧は [ci_contracts.json](../../tools/ci_contracts.json) が所有する。
[検査ツール](../../tools/check_ci_contracts.py) は PR trigger の欠落、filter、必須 job の
欠落・条件分岐・失敗許容、必須契約 step の省略、証拠 job の依存漏れを拒否する。既存の workflow-policy と
local CI から実行する。権限境界は [CI trust boundary](../../.github/security/CI_TRUST_BOUNDARY.md) に従う。

## 必須検証と範囲

| 変更・契約 | PR workflow / 必須 job | 実際の実行境界 |
|---|---|---|
| Core、CLI、Policy、承認、Git broker、共有 package | `test`: test matrix、race、e2e | unit/component/integration と隔離 fixture を使う出荷 process。ローカル Git transport 拒否は認証済み GitHub push の成功を意味しない。 |
| 配布・release 構成 | `test`: release-config、build | Linux 両 architecture、GoReleaser、installer archive を merge 前に検証。 |
| Incus lifecycle、network、egress | `incus-core-e2e`: incus-standalone、incus-core-e2e | 独立 runner の native 基盤、provider、出荷 controller/CLI。standalone の Docker 共存ルールを製品 Environment の egress に適用しない。 |
| Btrfs、Base、snapshot、transfer、保持 OCI | `incus-core-e2e`: incus-storage-cli、incus-host-tooling、incus-snapshots、incus-volume-base-build、incus-transfer、incus-evacuation-recovery、incus-maintenance | 独立した fresh runner ごとに通常の `haco` create/run でレビュー済み Incus/Btrfs 製品基盤を作り、その後に担当する native adapter または CLI/controller 検証だけを行う。job 間で privileged な Incus 状態は共有しない。全 packaged 受入ではない。 |
| Ubuntu installer・隔離 | `ubuntu-installer-e2e`: ubuntu-user-path | 未改変の配布 installer、通常ユーザー、製品 CLI の run/create/status/stop/start/delete と Workspace 保持、移行中 CLI の installed journey と kernel 検証。 |
| Windows 共通 release candidate | `windows-installer-e2e`: windows-package | release 相当の amd64 package を1回だけ build し、同一 workflow run の独立 Windows job へ同じ archive を渡す。 |
| Windows native client 境界 | `windows-installer-e2e`: windows-native-client-tests | packaged install と独立して native client / WSL 境界の focused test を実行する。 |
| Windows installer component 回帰 | `windows-installer-e2e`: windows-installer-component-tests | ConPTY driver assertion と PowerShell 5.1 の installer、停止待ち、exit、DNS、SSH diagnostic 回帰を独立実行する。 |
| Windows/WSL install・restart・reinstall | `windows-installer-e2e`: windows-installer-lifecycle | BAT、ConPTY、通常 WSL/Host entry、reinstall 前の terminate、Host データ保持、cold doctor を同一 runner 状態で検証する。 |
| Windows/WSL の v0.62.0 からの更新 | `windows-installer-e2e`: windows-release-upgrade | SHA-256 を固定した公開版で作業データと SSH 接続を用意し、同じ WSL 登録に候補版の BAT を適用する。環境、Git の変更、Base、スナップショット、OCI Store、Policy の保持と SSH 再接続を検証する。 |
| installed Environment egress | `windows-installer-e2e`: windows-egress | 独立した fresh packaged install で Environment HTTPS と direct-egress 拒否を検証する。 |
| Windows/WSL native interop | `windows-installer-e2e`: windows-interop | 独立した fresh packaged install で通常 Host entry と Windows executable/PATH/stdout/stderr interop を検証する。 |
| SSH・IDE・preview・transfer | `windows-installer-e2e`: windows-access | 独立した fresh packaged install で、許可ルールを事前追加せず default-deny Policy を保持した既定 Image を明示せずに使う通常の Environment 作成と Windows SSH を最初に検証する。その後、独自 Base の OpenSSH、VS Code、preview、transfer を検証し、専用 interop probe は重複させない。 |
| Host customization | `windows-installer-e2e`: windows-host-customization | 独立した fresh packaged install で Host setup の保存、replay、更新、失敗表示、clear を検証する。 |
| reclamation・保持データ | `windows-installer-e2e`: windows-reclamation | 独立した fresh packaged install で transfer fixture を保持し、Linux stage、Windows/public reclamation、回収後データを検証する。 |
| native notification review | `windows-installer-e2e`: windows-notification | 独立した fresh packaged install で native review registration と notification route を検証する。 |

branch protection には既存 check に加え `test-evidence`、`incus-core-e2e-evidence`、
`ubuntu-installer-e2e-evidence`、`windows-installer-e2e-evidence` を必須として設定する。
リポジトリ内のコードだけでは GitHub の保護設定は変更されない。証拠 job は `!cancelled()`
で必要 job と契約 step の実際の success を確認し、成功 job 内の skip・取消・欠落・失敗も成功として扱わない。履歴・artifact の
取得失敗も失敗であり、native 試験を focused probe の成功で代用しない。matrix の architecture や Go 系列ごとの成功記録も要求し、needs の集約成功で検証対象の削除を隠さない。

依存 job の失敗・skip 後も証拠検査を行う。workflow 全体の取消には従い、古い候補の
証拠 job が runner 待ちのまま concurrency 枠を保持しないようにする。既存の必須 check
も保持する。取消済み workflow は検証成功を証明しない。job-level の `always()` は
[GitHub の取消処理](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation)
でも継続する場合があるため、ここでは使用しない。

## 失敗と再実行

step の `[product]`、`[fixture]`、`[infrastructure]` は失敗した操作の責務境界を示す。
根本原因の断定ではない。product step で外部基盤障害が見つかる場合もあるため、診断を
調べて原因を決める。過去の分類のない step は `unclassified` のまま残す。

[ci_history.py](../../tools/ci_history.py) は読み取り専用 token で全 attempt とページ分割
された job metadata を取得する。各 workflow は workflow、source SHA、検証 SHA、run、
attempt、job、失敗 step、責務境界、同一 SHA の red→green を含む `ci-evidence.json` を
30日保持する。同じ workflow/event/source SHA の別 run や PR 再開も照合し、部分的な
再実行の成功で元の失敗を消さない。native Go コマンドは `ci-test-results.jsonl` に
期待するテスト名、PASS/FAIL/SKIP または結果欠落、終了コードと run の識別子も保持する。
各 attempt の workflow 結果も保持する。job が一件もない開始失敗も、後の attempt が
開始・成功しても消えない。attempt の識別子は記録された run と source SHA に一致する必要がある。
依存 job の成功後、Actions API で job の結果が欠落／null の場合だけ、上限付きの
最大180秒の読み取り待機で反映を確認する。以前の60秒では、完了したIncus製品jobの
反映を確認できず期限切れになった。元の記録と後の確定結果は別に保持する。
成功を確認できない必須job名も、集約処理の失敗出力に表示する。
失敗・取消・skip を待ち直して成功にはしない。
API エラーや確認期限の超過も失敗とし、workflow やテストの再実行は行わない。

失敗 attempt がある source SHA の証拠 check は失敗し続ける。自動免除や green 化する
retry はない。原因を修正するか、調査済み基盤障害の解決根拠を新しい commit に残す。
runner image や入力の変化も比較する。同じ source SHA だけで同等環境とは判断しない。
取消は flake と断定しないが、今回の必須 job が取消なら合格しない。

読み取り専用 `GITHUB_TOKEN` と `GITHUB_REPOSITORY=SLktEx/Hacocoon` を環境に設定して実行する。

```bash
python3 tools/ci_history.py --recent 100 --output /tmp/ci-evidence.json
```

直近最大100 run と、それぞれの全 attempt/job を調べる。全履歴の完全性は主張しない。
重要な結果と Issue リンクは [受入証拠](../status/acceptance-evidence.ja.md) に保持し、
Actions の保存期限前に report を取得する。credential、任意の process log、config dump、
外部 artifact 本体は report にコピーしない。

## 同期と隔離

Incus job は独立した使い捨て runner で、共通の署名済み LTS source と上限時間付き
`admin waitready` を使用する。他 job の準備状態を引き継がない。#607 の並列化の形を
実装し、#463 の Windows 所要時間目標は引き続き別の責務とする。

必須 provider test は名前を明示し、ちょうど1回 PASS したことを検証する。空の test
選択、前提不足の skip、command 失敗は成功ではない。通常の repository test で opt-in
native test が skip されることと、専用の必須 native job は区別する。

PTY 回帰は foreground command の出力を待ってから resize する。前の command 出力だけ
では readline の端末状態復元完了を証明できない。guest の state/address/DNS は条件で
確認し、poll 間隔を同期の根拠にしない。deadline は最後の失敗上限とする。Windows の
Host entry エラーは操作を retry せず driver を終了する。installer が所有する WSL 再起動は固定750ms待ちを使わず、正常な停止状態一覧を観測する。project cleanup は正常な一覧取得と
削除後の不存在確認を必要とし、query 失敗を削除許可や cleanup 成功にしない。
project の識別子は検証した JSON から取得する。Incus の CSV 表示では現在の project に
補足表示が付くため、その文字列を除去して削除権限へ変換することはしない。

## 外部依存

| 入力 | 制約・残る変動 |
|---|---|
| Actions | 完全 SHA 固定、PR は読み取り権限、secret を持つ workflow への信頼の橋渡しなし。 |
| Runner | Ubuntu 26.04 / Windows Server 2025 を明示。image build・kernel・同梱 package は GitHub が更新する。正確な image は Actions setup log に残る。VM 全体の不変性は保証しない。 |
| Go | 1.26.12 / 1.27.5、`GOTOOLCHAIN=local`、check-latest 無効。unit shuffle seed は615、race も実行。 |
| GoReleaser・OCI fixture・VS Code・ConPTY | 既存の正確な version、OCI archive SHA256、portable VS Code の検証、pywinpty 3.0.2。 |
| Incus CI 基盤 | 共通の署名済み Zabbly 7.0 LTS、鍵 fingerprint と server version 範囲の確認。LTS patch package は変動する。 |
| installer apt | 出荷 Ubuntu installer と repository をそのまま使用する。package mirror/version は外部入力であり、事前 install で製品の準備処理を隠さない。 |
| Ubuntu container / WSL image | 製品 Base と出荷 WSL metadata/hash 検証を使用。信頼された cache と検証付き download fallback を保持。alias/metadata は変動し、失敗時の比較対象となる。 |
| Internet・認証サービス | installed connectivity/Base の一部は外部可用性に依存する。認証 GitHub push は専用 credential が必要で、PR の非信頼コードには渡さない。 |

## その他の受入と残る制約

公開容量回収の間は、従来のworker存在確認に加え、Windows側のCIMだけで
`wslhost.exe`・`wsl.exe`・`vmmemWSL`のプロセス数を観測する。
個数が変わった時刻と経過時間を固定した項目で出し、helperのパス・引数・環境変数・
任意のCIM情報はログへ出さない。終端での観測に失敗しても元のworker失敗を保持する。
観測のためにWSLへ入らず、WSLの起動・停止、期限変更、容量回収の再試行もしない。
個数はWindowsアカウントから見えるWSL全体のもので、特定のdistributionだけではない。
0件でもディスク切り離しの証明にはせず、nativeの確認と保存済みの完了結果を正本にする。
Windows側のWSLプロセスが残っている場合と、それらが消えた後もディスクが接続中の場合を
区別する材料であり、Linuxサービスの特定や接続継続の原因確定ではない。
個数の観測不能は、受入の成否を変えない。

同じ観測で各`wsl.exe`の親を最大8段まで辿り、容量回収・SSH・エディタ・shell・
PowerShellなど固定した分類だけを集計する。実際のプロセス名・ID・パス・引数は出さない。
親が消えた場合、循環、子より後に作られた親は観測不能とし、未知の名前は`other`で止める。
WSL再起動元を絞る材料であり、プロセスの本人性や停止権限の証明には使わない。
親の分類が観測不能でもworkerの存在確認・完了判定は変えない。

Windows reclamation のデータ保持検証には、transfer fixture が公開 CLI で構築済みの
Base を使う。manifest に正確な名前と revision を記録し、後続の再接続では通常の
`haco env create --base` の前後でその記録を検証する。Base は保持 fixture とともに残し、
後続処理が使う前には削除しない。このデータ保持の assertion では、変動する外部の既定
イメージを暗黙に再解決しない。初回インストールと既定 Base の取得は通常の製品経路に残る。

main の repository/native 検証とmanual `real-git-push-e2e` は互換性を追加する。
Seed専用のprivate-registry手動jobは製品経路とともに撤去した。過去の受入を現行の永続Storeの
レジストリ互換性の証拠へ読み替えず、その確認は未完了として残す。`windows-wsl-image-cache` は download cache で、受入ではない。
公開・attestation・公開済み artifact の install は #370 の release 境界に残る。
互換性・stress の追加層を、直接変更した契約の PR 検証の代わりにしてはならない。

認証 GitHub push に相当する credential 不要の出荷 PR 成功経路はまだない。hosted image、
apt、製品 image alias も完全には固定されていない。native 失敗には原因に対応した修正と
新しい実行証拠が必要であり、成功と読み替えたり PR から外したりしない。静的検査と
repository test だけで Issue #615 の native 再現性条件を満たしたとは判断できない。
candidate/run に結び付いた結果を受入証拠に記録する。

Windowsのnative受入は、子プロセスが既存の30分制限に達した場合も、そこまでの工程出力を保持する。各出力は4 MiBまでで、先に成功表示があっても時間切れは失敗のまま扱う。切り詰めた場合は明示する。子プロセスの終了を確認してから診断を返し、製品操作を再試行しない。

## 任意のIncus VM実行能力

既存Incusワークフローの`incus-vm-probe`は、新しいUbuntu 26.04のGitHub-hosted
runnerで独立して動き、#258の基盤能力を調べます。HacocoonのVMバックエンドの
追加やsystem-container契約の変更ではありません。完了した`supported`、または
根拠のある`unsupported`を調査の成功とします。準備・イメージ取得・ネットワーク・
観測・ライフサイクル・削除の失敗はジョブの失敗で、実行能力は未確定です。
containerへの代替、失敗の黙認、self-hosted runnerの要件はありません。

署名鍵を固定した7.0 LTS共通準備を再利用し、このrunnerだけに同じ版の`incus`
パッケージとVM依存を追加します。ドライバー能力のキャッシュを更新するためdaemonを
再起動します。`images:ubuntu/26.04 --vm`をCPU 2個・メモリー1 GiB・初期化済み既定
プールのrootディスクで起動します。profileを継承せず、NIC・Hostディレクトリー・
管理socketを接続しません。agent経由のexecでPID 1がsystemd、状態がrunning/degraded
であることを確認し、停止を観測して再起動後も繰り返します。作成できたイメージの
fingerprintを結果に保存します。

`receipt.json`にはKVMデバイス・権限・クライアントAPIの観測、x86の仮想化
フラグ、必須のIncus/kernel/OS識別情報、起動終了値、ライフサイクル結果、VM不在の確認を
記録します。同梱の基盤記録にはrunnerイメージ・SHA・run・attemptを残します。
クライアントの`/dev/kvm`アクセス権をroot daemonの権限と同一視しません。
デバイス不在に加え、実際の起動がIncus固有のKVM不在エラーを返した場合だけ
`unsupported`にします。サーバー識別情報の欠落・不正、不明な起動エラー、権限不足、
タイムアウトは未確定のままです。
生のprovider出力・任意設定・環境変数全体・認証情報は保存しません。

エラー判定はIncus 7.0.1の
[instance type拒否](https://github.com/lxc/incus/blob/v7.0.1/internal/server/instance/instance_utils.go)と
[QEMUドライバー観測](https://github.com/lxc/incus/blob/v7.0.1/internal/server/instance/drivers/driver_qemu.go)、
[remote operationのエラー形式](https://github.com/lxc/incus/blob/v7.0.1/client/util.go)に
基づきます。他の観測はIncus JSON APIのinstance/server/operation項目を使い、
空のoperation mapを省略しないraw応答の本文を検証します。raw queryはAPIエラーでも
終了値0となるため、CLI終了値とAPI成功の両方を確認します。KVM診断には
[Linux KVM API](https://docs.kernel.org/virt/kvm/api.html#kvm-get-api-version)を使います。
試験は実行成功、正確な拒否、クライアント権限差、不正・失敗した観測、部分作成、
タイムアウト、所有者差替え、削除失敗を扱います。fixtureの成功は実VMの受入ではありません。

初期化済みの隔離Incusホストでも、GitHub専用分岐なしで同じ処理を実行できます。
未使用の数字による名前と、自分だけが開ける記録先ディレクトリーを選びます。

```bash
receipt_root="$(mktemp -d)"
TMPDIR="$receipt_root" python3 tools/incus_vm_probe.py probe --name hci-123-1-vm
TMPDIR="$receipt_root" python3 tools/incus_vm_probe.py cleanup --name hci-123-1-vm
```

記録先は`$receipt_root/hacocoon-incus-vm-probe-<uid>-hci-123-1-vm/receipt.json`です。
`<uid>`は実行ユーザーの実効UIDです。CIもrunner temp配下に同じ規則の専用ディレクトリーを
使います。任意の出力パスを指定する引数はありません。ディレクトリーを0700で排他的に
作成し、所有者・権限・symlink不在を検証したdescriptorを保持します。固定名の0600記録を
descriptor相対で読み書きし、既存ファイルの種類・識別の変化は拒否します。読み取りは64 KiB
までです。更新は同じディレクトリー内の排他的な一時ファイルから置換し、記録と
ディレクトリーをfsyncします。親パスの差替えで別の場所へ書き込みません。

作成・削除は指定した名前とランダムな所有マーカーのVMだけです。既存名・既存記録先は
拒否します。公開されたサーバー証明書のfingerprintを起動前に保存し、cleanupが別daemonを
見ていたら停止します。削除前にdaemon処理の完了とVM所有を照合し、最後に不在を確認します。
一覧取得の失敗は削除許可になりません。予約前にsetupが失敗して専用ディレクトリーが
存在しなければcleanupは不要です。既存の不完全・不正な記録は失敗のままにします。
通常のイメージ取得キャッシュはdaemonに残します。中断後の削除には元と同じ`TMPDIR`と
名前を使い、次の調査には新しい名前かtemp rootを使います。`supported`はそのrunnerで
将来の任意バックエンドを検討できる根拠であり、製品の受入や全GitHub runnerイメージの
保証ではありません。決定的な実行結果は[受入記録](../status/acceptance-evidence.ja.md)に残します。
