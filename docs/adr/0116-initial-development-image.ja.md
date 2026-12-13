# ADR 0116: 初期開発ImageをHost setupで準備する

Status: accepted

日本語 | [English](0116-initial-development-image.md)

新規インストールでは生のUbuntu Imageを選んでいました。そのため通常SSH setupが
Environment内でOpenSSHを取得しようとし、default-deny Policyが正しく拒否していました。
最初のエディタ接続前にpackage用の例外を要求するため、既定の開発導線が不完全でした。

同梱のOpenSSHレシピと[ADR 0114](0114-trusted-host-nested-packer.ja.md)の
trusted Host Packer/import境界を再利用します。初回Host setupはツールの準備後に
一つのresource準備を実行し、既定設定が未設定の場合だけ公開済みImageを選択します。
Host setupへ再入せず、予約されたraw Imageの対応やEnvironmentの通信権限は変更しません。

操作の記録にはHostレシピの非公開な原子的storeとlockを再利用します。
起動前にランダムな操作固有Base名を記録することで、利用者が共通レシピ名で通常buildした
aliasを上書きしません。設定保存だけが失敗した場合は成功を確認したimmutable公開結果を
再利用し、不明な試行や置換されたImageは拒否します。既存の既定値や並行した明示選択を優先します。

setup所有の外側transient unitで、setup残期限から取消の猶予を引いた時間をbuildへ与えます。
後始末と結果回収は呼出元の期限後も上限付きで継続し、CLIによる正確なPacker workerの
取消を可能にします。通常Packerの既定実行時間は変えません。
worker終了や応答消失だけでは公開・後始末を証明できないため、不明な証拠を保持して
既存の明示的な復旧へつなぎます。

自動Policy例外、製品不足を隠す試験側package導入、Physical HostでのHCL実行、
共通名aliasの上書き、公開不明後の自動再試行、新しいjob APIや第二のBase台帳は採用しません。
管理Baseのbuild成功だけでは新規Windows SSHを証明できません。
通常の既定Image・open・SSH経路を、Policyを変更せずに検証する必要があります。

動作・復旧・制限は[作成仕様](../design/environment-creation.ja.md#初期imageの準備)が管理します。
