# 内置工具

> 返回 [README](../README.md) · 相关：[配置参考](configuration.md) · [English](en/tools.md)

| 分组 | 工具 | 说明 |
|------|------|------|
| 文件与执行 | `bash` | 在工作区执行 shell 命令，单次超时 120s，超大输出只保留尾部 |
| | `read_file` / `write_file` / `edit_file` / `glob` | 工作区文件读写与精确替换、glob 匹配（最多 2000 条，拒绝链接逃逸） |
| | `grep` | 纯 Go 正则搜索文件内容（返回 `路径:行号:内容`，支持 `path`/`include`/忽略大小写/`max_results`，跳过二进制、符号链接与 VCS 目录；默认免审批，越界 `path` 走越界审批闸） |
| 产物 | `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact` | 按会话保存、读取、列出版本与删除产物；单版本上限 10MB，只存放在配置目录 `artifacts/` 下，不写入工作区 |
| 技能与记忆 | `list_skills` / `load_skill` / `load_skill_resource` | 枚举、加载 SKILL.md 与技能资源文件（单资源上限 50MB） |
| | `memory_write` / `memory_read` | 整份覆盖写入记忆与读取全文（写入仅主 Agent；读写可在设置页按工具配置审批） |
| 协作与上下文 | `todo_write` | 维护当前回合计划（整表替换），计划面板同步展示 |
| | `spawn_subagent` | 启动子代理处理子任务，返回最终摘要；子代理默认最多 30 轮（默认或具名子代理均可配置 1-100 轮）且不可递归 |
| | `compact` | 主动压缩历史摘要以释放上下文 |
| | `ask_user` / `get_current_time` | 向用户提问（0~4 个快捷选项 + 自由输入）/ 查询当前日期时间（默认系统本地时区，可按 IANA 时区名查询其他时区） |
| 网络 | `web_fetch` / `web_search` / `send_email` | 抓取公开网页 / 联网搜索 / 经已配置 SMTP 发信 |
| 定时任务 | `create_schedule_task` / `list_schedule_tasks` / `delete_schedule_task` | 创建、列出、删除周期或一次性定时任务 |

工具可用范围：主 Agent 默认拥有全部 27 个内置工具（受设置页全局开关限制），其中 `memory_write`、`ask_user` 仅主 Agent 可用（`memory_read` 只读工具同时供主 Agent 与定时任务使用）；定时任务 Agent 使用共享工具表（含定时任务工具）、只读记忆工具 `memory_read` 与按会话作用域注册的 5 个产物工具（不含 `memory_write`、`ask_user`），可派生子代理但子代理不可递归；子代理不访问记忆与定时任务，权限默认不开放任何工具/MCP/技能，需要按可用工具显式勾选（可开内置工具为 `bash` / `read_file` / `write_file` / `edit_file` / `glob` / `grep` / `get_current_time` / `send_email` / `save_artifact` / `load_artifact` / `list_artifacts` / `list_artifact_versions` / `delete_artifact`），全局停用项不可选且运行时不加载；技能目录与技能工具由子代理的可用技能控制（未配置与空列表均表示无技能，需显式列出已启用技能；技能工具自动启用，不再单独出现在可用工具中），MCP 工具由 MCP 服务器权限（用户配置的显式 `mcpServers` 列表）单独控制。设置页关闭某个工具后，它会从提示词和工具池中移除（设置页工具列表覆盖全部内置工具，含主 Agent 专属工具）。
