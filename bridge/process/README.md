# 外部进程插件按需启动

默认启动方式不变。只对经过审核、只注册工具、无需订阅事件的插件启用。在宿主的 `crewbase.patch.yml` 中，给现有 `plugins` 条目的 `config.process` 增加以下配置。若是直接配置 `runtime: process` 的条目，将 `onDemand` 放在该条目的 `config` 下。

```yaml
onDemand:
  hello-py:
    protocolVersion: 1
    name: hello-py
    version: 0.1.0
    tools:
      - name: py_hello
        description: Greet someone from a Python plugin.
        category: none
        params:
          type: object
          properties:
            name: {type: string, description: Who to greet}
```

示例对应 `examples/plugins/hello-py`。宿主仍会检查已批准的权限、沙箱及重名工具。清单来自宿主配置，插件自身不能选择启用。启动后状态为 `idle`，只有代理工具可被发现。首次调用才拉起进程，并发请求共享同一次握手。握手返回的版本、名称和工具定义（包括顺序、超时和参数）必须完全匹配，出现额外注册或清单变化时拒绝调用。更新版本时同步审核宿主清单，删除对应配置可恢复常驻启动。

请求完成后进程保持可用，崩溃后只在下一次请求时尝试重启，已有的请求绝不自动重发。热更新或卸载时撤销代理并结束进程。需要提示片段、Hook、事件、通知、凭证服务或 UI 的插件继续使用默认常驻方式。
