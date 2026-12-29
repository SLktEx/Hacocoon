# 管理対象Gitの操作

[English](git-workflow.md) | 日本語

[はじめての開発環境](getting-started.ja.md)を終えた方向けに、Gitの権限設定、
複数リポジトリ、承認の保存を説明します。認証は信頼された `haco-host` に残し、
EnvironmentにはGit専用の仲介接続だけを渡します。
managed Git WorkspaceからEnvironmentを作成すると、この仲介接続は自動で配線されます。
`haco doctor <env>`で環境のGit接続を診断します。Git接続の失敗が確認された場合は、
`haco doctor --fix <env>`で修復します。リモートへのfetch・pushや承認ルールの変更は行いません。
Gitを使わないWorkspaceは対象外で、停止中・状態不明の場合は修復しません。
従来の利用者向け`haco git connect`コマンドは削除しました。

<a id="configure-git-policy"></a>
## Gitの権限設定

信頼された管理側で `haco config --edit` を開き、次の**ルール項目**を
`policy.rules` に追加します。revision、既存ルール、保存済みの選択、既定値を保持してください。
設定全体を置き換えるJSONではありません。
登録したURL・リポジトリID・Environment・既存ブランチに置き換えます。
公開リポジトリの例は読み取りに使えますが、GitHubのpush権限を与えるものではありません。

```json
[
  {
    "capability": "git.repository", "action": "fetch",
    "environment": "sample-dev", "resource": "https://github.com/SLktEx/Hacocoon.git",
    "attributes": {
      "repository": "sample", "remote": "https://github.com/SLktEx/Hacocoon.git",
      "target_ref": "refs/heads/*", "old_oid": "*", "new_oid": "*", "operation_id": "*"
    },
    "decision": "allow", "reason": "Read all branches of this registered repository"
  },
  {
    "capability": "git.repository", "action": "push",
    "environment": "sample-dev", "resource": "https://github.com/SLktEx/Hacocoon.git",
    "attributes": {
      "repository": "sample", "remote": "https://github.com/SLktEx/Hacocoon.git",
      "target_ref": "refs/heads/main", "old_oid": "*", "new_oid": "*", "operation_id": "*",
      "update_kind": "fast-forward"
    },
    "decision": "require-approval", "reason": "Review the exact push"
  }
]
```

要求の全属性がルールに必要です。この例ではリポジトリを固定して全ブランチの読み取りを許可し、
pushはmainだけを毎回確認します。main限定の読み取りルールは全ブランチfetchを許可しません。cloneではpush許可を保存しません。
個別refの読み取り拒否がある場合は一覧全体を拒否し、オブジェクト取得時にも各refのPolicyを再確認します。
コミットID・操作IDは変動可能です。pushの`update_kind`は更新なら`fast-forward`、新規なら`create`で、
この項目のないルールは拒否されます。開発ブランチを確認付きでpushするには、その正確な
`target_ref`と対象update kindに`decision: require-approval`のpushルールを追加し、mainのルールは
維持してください。既定denyなら対応ルールのないブランチ／種別は拒否、既定require-approvalなら
共通reviewで確認されます。
[Policyの優先順位](../design/policy-and-capability-foundation.md#matching-rule-precedence)は
記載順によらず、拒否、承認要求、許可の順です。

信頼された側が上流Gitに接続するため、EnvironmentにGitHub認証情報や認証付きプロキシは不要です。
パッケージ取得やアプリのDNSには別途ネットワーク権限が必要です。

## 中断したpushを確認する

pushが失敗・中断したら、信頼された管理側でEnv名を指定します。

```bash
haco git status sample-dev
haco git reconcile sample-dev
```

`status`は最後に要求したpushの保存記録を読み、リモートには接続しません。
`reconcile`は対象ブランチの読み取りについて新しくPolicy・承認を確認し、現在位置を照合します。
提案したcommitとの一致、送信前のcommitとの一致、ブランチ不存在、別commitへの移動を表示します。
一致だけでは誰が変更したかを断定できず、元のpushが未確認なら未確認のままです。
共通Capabilityの完了とGitの送信確認は、JSONでも別の事実として保持します。
どちらの操作もpushの再送や、中断した承認の復元は行いません。

識別子・OIDを読む場合は`--json`、過去の要求を選ぶ場合は`--request <request-id>`をEnv名より前に
指定してください。実行中・承認待ちなら終了を待ちます。送信前記録の欠落、Env世代・取得元所有者の
変更、現在の接続の欠落、監査破損は照合を拒否します。別の対象を推測せず保持記録を確認してください。
送信所有権を記録していない旧版の要求は、このコマンドで照合できません。

その後Env内でfetchし、リモートとの差分を見直してから、必要なら通常のpushを新しく行います。
新しいPolicy判断とリモートの正確な状態確認が必要です。mainのpush承認は維持します。
開発ブランチの実装であり、新しい処理の外部認証Git・導入済みクライアントでの受入は未確認です。
[記録と照合の契約](../adr/0086-git-push-reconciliation-evidence.md)も参照してください。

## 取得・コミット・push

Environmentでは通常の `git status`、`git fetch origin`、`git pull --ff-only`、
`git add`、`git commit`、`git push` を使います。
1回のbatchで最大1024個のSHA-1ブランチを取得できます。各ブランチのpack上限は16 GiBです。
転送全体をメモリに保持せず少しずつ受け渡し、一つを取り込んでから次を取得します。
batchの合計を32 MiBに制限しません。
fetchは既存のローカルブランチ履歴を再利用し、既存ブランチへのpushは、
一覧にある更新前の履歴が手元にある場合に再送を省きます。新規ブランチでも、一覧にある
利用可能な祖先を新しい読み取り確認後に再利用します。対象のheadが移動したり読み取りを
拒否された場合は、エラーを確認してfetchしてからやり直してください。pushはまだ送信
されていません。利用できる祖先がなければ全体packが必要です。中断・不完全な転送は
失敗するため、エラーを確認してからやり直してください。
`git branch -r`で一覧を見て、たとえば`git switch --track origin/feature/example`で
既存ブランチへ切り替えます。pushは新規ブランチ一つ、または既存ブランチ一つの
fast-forwardに対応します。たとえば`git switch -c feature/work`で作成・commit後に
`git push -u origin feature/work`を使います。新規作成も固定commitを示して個別に承認し、後続更新とは
別に判断します。force push、ブランチ削除、複数refのpush、LFS、submoduleは延期されています。
移動・削除されたheadは拒否するため、再fetchで最新状態を確認してください。巨大レポの受入を意味しません。

Workspaceは全ブランチのfetch設定を持ちます。

pushの待機中、別の信頼されたHostターミナルで確認します。

```bash
haco git pending
haco git approve <id>
# 同じ要求を拒否する場合:
haco git deny <id>
```

実行する判断は一つです。リポジトリ、URL・ref、Environmentと作成時の識別子、
変更前後のコミット、差分の概要を確認してください。
承認は固定された提案に適用され、後で移動したブランチには適用されません。
拒否すると上流は変わらず、再度pushすると新しい要求になります。

タイムアウトや通信・監査の失敗時は、再試行前に認証済みの信頼された側から上流refを確認します。
外部への書き込みは完了している可能性があります。応答がないことは未実行の証拠になりません。

## 確認した選択を保存する

```bash
haco git approve --save env <id>
haco git approve --save all <id>
haco git deny --save env <id>
haco git approve --save ask-env <id>
```

各行は選択肢です。`env` は今回作成したEnvironmentに限り、
`all` は他のEnvironmentや将来作成するものも明示的に対象にします。
`deny --save all` は全体への拒否を保存します。
`ask-env` と `ask-all` は今後の承認要求を保存し、今回の判断はapprove／denyで別に指定します。
`--save` を省略するとPolicyを変更しません。

保存した選択は対象ブランチを固定し、新規作成とfast-forward更新を区別します。
`feature/work`の作成を許可しても、その次の更新やmainへのpushは許可されません。
承認待ち中に同名refが作られた場合も、新規作成で上書きしません。競合時は上流を確認・fetchし、
新しく判断してください。承認の自動再試行は行いません。

保存した許可は管理者の拒否・承認要求を上書きしません。
上の例は毎回確認する設定です。繰り返し許可する必要があれば、管理者ルール自体を確認します。
取り消すときは[`haco config`](../reference/configuration.ja.md)で対応する保存項目を削除します。
保存結果の成功には永続化と監査が必要ですが、その後の実行が失敗しても設定が残る場合があります。

## 一度登録して、Workspaceごとにブランチを選ぶ

信頼された管理端末で実行します。次の二つのブランチが取得元に存在することが前提です。

```bash
haco repo add sample https://github.com/OWNER/REPO.git
haco workspace create --repo sample --branch main main-work
haco workspace create --repo sample --branch feature/task task-work
```

取得元の登録にはブランチを保存しません。Workspaceの `--branch` を省略すると、
リモートの現在の既定ブランチを解決します。コピー前に選択ブランチを取得するため、
登録後に追加されたブランチも同じ取得元で利用できます。各Workspaceは独立した
初期チェックアウトをそれぞれ保持します。読み取りとpushは引き続きrefごとのPolicyで判断します。
パスによる準備と集合では各取得元の既定ブランチを使います。現在 `--branch` を
指定できるのは、単一リポジトリの `workspace create` です。

`repo add` はGit本来の転送件数・進捗をstderrへ表示し、`--json` 指定時もstdoutには
結果だけを出します。未知のリモートメッセージ・URL・パスは表示せず、既知の失敗は
認証情報を含まない診断に変換します。従来のエージェントの5分制限はなく、完了または
キャンセルまで処理を続けます。Ctrl+Cやクライアント切断で処理を中止します。
作成途中の中断では所有記録を復旧必要として保持するため、再実行前に `repo list` を
確認してください。準備中断からの一般的な復旧は未完了です。
従来の `repo clone --branch` コマンドは削除されています。

## 登録名と作業先

`haco repo list` は一意ならリポジトリ名、同名なら所有者付きの名前を表示します。
例えば `team-a/api` と `team-b/api` があれば、`haco repo inspect team-a/api` のように指定します。
曖昧な `delete api` は削除しません。所有者でも区別できない場合は端末で接続先を選ぶか、
一覧のIDを指定します。キャンセルすると変更しません。

新規登録では末尾の `.git` を除き、大文字・小文字を保ちます。上の順なら作業先は
`/workspace/api` と `/workspace/team-b-api` です。さらに衝突したら
`haco repo add --directory api-alt <URL>` で空いている名前を指定します。
同じリモートの再登録ではIDを再利用します。既存の `/workspace` やID形式のマウントは維持します。

## 複数リポジトリ

取得元を登録して、それぞれの既定ブランチから一つの集合を作ります。

```bash
haco repo add first https://github.com/OWNER/FIRST.git
haco repo add second https://github.com/OWNER/SECOND.git
haco workspace create --repo first,second both
haco env create --workspace managed:both both-dev
```

`/workspace/FIRST` と `/workspace/SECOND` で作業し、それぞれ独立した `.git` を使います。
Environment作成時に全managed memberのbrokerが自動で配線されますが、この時点では上流remoteへ
通信しません。両方の取得元にPolicyを設定します。一つの利用権の予約が集合全体を所有し、
メンバーを別々に貸し出すことはできません。各マウントの外に書いたデータはEnvironmentだけに属します。
メンバー構成の変更と、中断した集合の復旧は延期されています。

## 保持するデータとインポート

停止では作業と利用権の予約が残ります。Environmentを削除してもWorkspaceは残りますが、
Workspace自体の削除ではGit情報も失われます。
取得元・Workspace・Storeの整理は[データの寿命](data-lifetime.ja.md)を参照してください。
Workspaceの記録が接続先として使っている取得元は削除できません。

インポート済みのGitHub接続先は、同じID・URLを明示的に登録した取得元だけに再接続できます。ブランチは保存済みWorkspaceの指定を維持します。
ファイル接続先と旧形式のインポートはオフラインのままで、同名の取得元を作っても有効になりません。
[インポート後のGit再接続](../design/git-and-github-capability.md#reconnect-an-imported-github-workspace)を参照してください。
インポートした実機でのfetch／pushは未確認です。

権限境界は[Git設計](../design/git-and-github-capability.md)、
コミットごとの成功・失敗・保持した検証データは[受入記録](../status/acceptance-evidence.ja.md)にあります。

## レポの構成を変える

元のEnvを停止し、コピー先の空ディレクトリを用意して、使うレポ全体を選びます。

```bash
haco env stop work-task
mkdir task-next
haco workspace fork --repo first,third --path ./task-next --name task-next ./task
haco open ./task-next
```

`first`は元の変更を引き継ぎます。`third`は先に`haco repo add`で登録してください。
選ばなかったレポも元の作業には残り、OCIデータは独立して複製します。
`--repo`を省略すると全レポを引き継ぎます。
[複製の仕様](../design/workspace-workflow.md#choose-the-copys-repositories)を参照してください。

[手元のcheckout・linked worktreeを独立した保持作業へ取り込む](../design/workspace-input.ja.md)手順も利用できます。
