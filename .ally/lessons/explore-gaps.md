# 隐藏的子代理活动不分隔主聊天工具组

子代理在主代理的命令和读取之间追加记录时，聊天列表不显示这些记录。如果建立行索引时仍清空 `groupTail`，相邻的命令就会单独显示为 Ran。

在 `desktop/transcript_rows.go` 中，归属父卡片的记录只登记归属，其他隐藏子代理记录在重置组头前跳过。分组区间内可能有空隙，统计和展示只计入真正的组成员。可见的子代理调用和通知仍然分组。

`TestToolGroupsSkipHiddenSubagentRecords` 验证增量追加、完整重建、分页和错误归属；`TestToolGroupsStopAtVisibleMessages` 验证可见消息仍能拆组。
