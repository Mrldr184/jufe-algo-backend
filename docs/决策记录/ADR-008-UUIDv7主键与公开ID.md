# ADR-008 · UUIDv7 主键与字符串公开 ID

> 状态：Accepted　日期：2026-12-07

## 背景

- 尚未发布、无旧数据；需要不可枚举、可分布式生成、时间有序的公开 ID。
- 自增 ID 会泄露规模且迁移/合并困难；UUIDv4 随机导致索引局部性差。

## 决定

- 所有实体主键使用 UUIDv7（app 生成，google/uuid NewV7）；JSON/路径中一律 string。
- 高写入表（ojdata.submissions）同样使用 UUIDv7；外部平台提交号存 external_submit_id 并建唯一键。

## 后果

- 索引体积略增；UUIDv7 时间有序，B-tree 插入友好。
- 禁止在 API 暴露自增序列；需要人读编号时单独加业务编号字段。
