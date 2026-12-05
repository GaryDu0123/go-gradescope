# go-gradescope

[English](README.md) · 简体中文

非官方 Gradescope Go SDK，支持 Go 1.22 及以上版本。项目由 Python 仓库 [nyuoss/gradescope-api](https://github.com/nyuoss/gradescope-api) 的 [586ad51](https://github.com/nyuoss/gradescope-api/commit/586ad51) 版本改写而来，使用 Go 标准库直接访问 Gradescope。原项目的 MIT 许可证和版权声明见 [LICENSE](LICENSE)。

## 安装

仓库发布到模块路径后，可以直接安装。

```sh
go get github.com/GaryDu0123/go-gradescope
```

本地接入 `course-sync` 时，如果两个目录位于同一父目录，在 `course-sync` 下运行：

```sh
go mod edit -replace github.com/GaryDu0123/go-gradescope=../go-gradescope
go get github.com/GaryDu0123/go-gradescope
```

## 多账号

创建一个 `gradescope.Client`，对每个账号分别调用 `client.Login(ctx, email, password)`。多个登录可以并发执行，每次成功登录都会返回一个独立的 `Session`。在服务端可以按连接 ID 保存各自的 `Session`，后续同步时直接复用。调用某个会话的 `Logout` 只会结束该会话。多个 goroutine 可以同时使用同一会话查询数据。

[英文 README](README.md#multiple-accounts) 提供完整的双账号并发示例。

| 方法 | 用途 |
| --- | --- |
| `NewClient` | 创建可复用的客户端，通过 `Config` 配置站点地址、HTTP 超时和 Transport |
| `Login` / `Logout` | 建立或结束单个会话 |
| `ListCourses` | 获取账号的学生课程及教师课程 |
| `ListAssignments` | 获取学生或教师视图中的作业、日期和成绩 |
| `ListCourseMembers` | 获取课程名册 |
| `ListExtensions` / `UpsertExtension` | 查询或更新学生的作业延期 |
| `UpdateAssignmentDates` / `UpdateAssignmentTitle` | 设置作业时间窗口或标题 |
| `UpdateAutograderImage` | 设置编程作业的 Autograder 镜像 |
| `UploadSubmission` | 上传作业文件并返回提交链接 |

登录使用 Gradescope 邮箱和密码，适用于已设置 Gradescope 密码的账号。学校 SSO 和 MFA 流程当前不在 SDK 范围内。作业缺少截止时间时，相应字段为 `nil`。教师操作需要账号具有该课程的相应权限。

```sh
go test ./...
go vet ./...
```
