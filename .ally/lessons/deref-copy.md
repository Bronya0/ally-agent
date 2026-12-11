# 无引用时不重建 schema 树

2026-11-01 · schema · medium

相关文件：`internal/tools/schemautil/schemautil.go`

原位置：`internal/tools/schemautil`

cloneMap 后 resolveNode 无条件重建全树，无 $ref 时白拷一遍；按 hasAnyRef 跳过。
