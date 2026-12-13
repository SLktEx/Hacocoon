# 通常の開発環境

[English](default-development-session.md) | 日本語

通常は`haco repo add <URL>`に続けて`haco open`を実行します。
最後に開いたEnvironmentを再開し、停止中なら起動します。Environmentがなければ
既定Imageから作成します。Repositoryが0件でも利用できます。
新しい作業は`haco open --new [IMAGE]`で始めます。

作成元の優先順位、変更できない構成、既定Imageの保存、Volumeの寿命、失敗時のcleanupは
[Environment作成](environment-creation.ja.md)が定義します。最後に開いたEnvironmentは
controller catalogに保存します。旧`~/.haco-default`の準備記録は読み書きしません。
既存Environmentのデータを削除したり、自動移行したりすることはありません。

既定はRemote-SSHを導入したVS Code、`--client ssh`ならシェルです。
`--client none --json`はデスクトップ接続なしで開き、Environment情報を返します。
進捗はstderr、結果はstdoutに出力します。SSH接続は選択済みEnvironmentの所有者を
確認し、同名資源が差し替わっていたら接続権限を与える前に拒否します。
承認待ちは`haco approve`、Policyの拒否は`haco config --edit`で明示的に確認します。
open自体は権限を与えません。

クライアントを閉じてもEnvironmentは停止しません。エディタ起動失敗でも作成済みの
作業環境を保持し、同じopenを再試行できます。壊れた既存環境は自動修復・再作成しません。
ディレクトリ参照は独立管理Workspaceの明示操作として残り、通常openの選択には使いません。
[日常操作](../reference/daily-workflow.ja.md)、[旧設計判断](../adr/0111-default-development-session.ja.md)、
[現在の設計判断](../adr/0113-unified-environment-creation.ja.md)を参照してください。

`haco open --select`は既存Environmentを明示的に選び、同じopenサービスで開いて
last-openedを更新します。通常のopenでは選択画面を要求しません。

## 非rootによるローカルGit作業の継続

既存Packer実機試験は、二つのCLI actorが順番に作業を引き継ぐ限定的な受入を定義します。
配布済みの公開recipeにGitの明示provisionerを加え、通常のPacker build/importで別の
カスタム開発Baseを作ります。GitはそのカスタムBaseの前提で、既定Baseへ追加しません。
公開Git実行ファイル、shell、共有ライブラリだけからオフラインDocker imageを作ります。

一つの私有Environmentに、独立した所有権のOCI StoreとWorkspaceを割り当てます。
actorは正確なDockerコンテナ一つをUID/GID 1000で共有し、通信なし、rootfs読取専用、
新しく作った試験所有Workspaceサブツリーだけをmountします。管理socket、Host home、
Git設定、認証情報はworkloadへ渡しません。通常の`haco exec`は毎回終了を待ってから
次を呼びます。最初のlocal commit後、同じbranch/HEADを保って編集と小さなshell試験を
往復し、tracked二ファイルの未commit変更とuntracked一ファイルを残します。
remoteは登録せず、system/global Git設定、hooks、署名、credential helperを使いません。

通常の`haco env stop`と`haco env start`でEnvironment、Workspace、immutable Base、
OCIの正規identityを保持する必要があります。Dockerは明示起動まで停止したままとし、
同じ既存コンテナを再開します。追加編集の前にbranch/HEAD/dirty status、Git版、
有界なファイルhash、local Git config/indexを含むUID/GID 1000の所有権、私有home/cacheの
印を照合します。所有権不明や試験失敗では資源を残し、成功時だけ正確なコンテナと正規の
所有資源を片付けます。既存の呼出し単位・親操作の期限は維持します。

受入の判定には正確なchecked sourceの実機結果が必要です。Environment一つ、Docker
コンテナ一つ、同時作業command最大一つ、AI推論ゼロ件と数えます。人間によるVS Code編集、
Codex認証・推論、通常managed checkoutの非root利用、外部Git操作の実証ではありません。
managed checkoutのroot専用`.git/config`とBroker権限は維持します。これは所有サブツリー内の
新しいlocal repositoryで、既存ユーザーデータの権限移行ではありません。
