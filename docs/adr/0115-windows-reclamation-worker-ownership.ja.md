# ADR 0115 — Windowsでの容量回収workerの所有

日本語 | [English](0115-windows-reclamation-worker-ownership.md)

[Windows実機での調査](https://github.com/SLktEx/Hacocoon/pull/771)では、
通常の起動でWindowsエラー5が返った際、起動元のJobで明示的・暗黙的な
breakawayが禁止され、最後のハンドルを閉じるとプロセスが終了する設定でした。
容量回収中はWSLが停止するため、処理を始めたHostと独立したworkerが必要です。

Windowsインストーラーはディスク登録成功後、利用者SIDとWSL登録GUIDごとに、
要求時だけ実行するタスクを1件作成します。常設helperを参照固定し、その正確な
実行ファイル・登録GUID・workerモードを指定します。実行時の引数は準備済みの操作GUID
だけです。対話ログオン中の利用者を最小権限で使います。トリガー、保存した資格情報、
自動再実行、重複実行の予約はありません。再導入時は既存タスクの所有者、利用者と
SYSTEMに限定したACL、アクションと設定を照合します。競合したタスクは確認が必要です。
ディスク登録が成功しタスクだけを利用できない場合は、インストーラーが警告を出します。
制限されたJobでは、操作を保存する前にタスクを確認します。通常のインストーラーを再実行すると
不足していたタスクの登録を完了できます。

起動元Jobで両方のbreakawayが禁止されていると確認した場合に限って、タスクがworkerを
所有します。それ以外は従来の切り離したプロセスで実行します。起動要求は1回です。
タスク側でも常設helperを参照固定し、同一所有者のパイプを確認し、準備済み操作と登録を
再検証してから準備完了を返します。起動側はWindowsから接続先PIDを取得します。
WSLの停止・圧縮にはLinuxでのdiscardの結果とWindows側のディスク検証が必要です。
応答の消失や対話トークンがない場合は保存した操作を確認します。Jobの設定変更や
権限昇格は行いません。worker自身の処理期限は10分、タスクの実行期限は15分です。

タスク名は `Hacocoon-Reclamation-<利用者SID>-<区切り文字なし登録GUID>` です。
インストールを完全に削除する場合、所有者は実行中の容量回収がなく、アクションが
対象の常設helperを指すことを確認してから、そのタスクをタスク スケジューラで削除できます。
既存環境には通常のインストーラーによる更新時にタスクを導入します。

- [タスクのセキュリティと対話ログオン](https://learn.microsoft.com/windows/win32/taskschd/security-contexts-for-running-tasks)
- [要求時に渡す引数](https://learn.microsoft.com/windows/win32/api/taskschd/nf-taskschd-iregisteredtask-run)
