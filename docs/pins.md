# godpack pins

Каталог генерируется командой
`godpack pins list --markdown --offline`; не редактируйте вручную.

`in.*` — входы (события/состояние) для подписчиков;
`out.*` — выходы (действия), которые можно вызвать.

| Pin | Kind | Mode | Delivery | Stability | Providers | Title |
|---|---|---|---|---|---|---|
| `in.agent.event` | in | event | live | beta | - | Agent event |
| `in.egress.denied` | in | event | live | beta | - | Egress denied |
| `in.egress.policy-changed` | in | event | live | beta | - | Egress policy changed |
| `in.egress.state` | in | state | state | beta | - | Egress policy state |
| `in.git.hook` | in | event | live | beta | - | Git hook |
| `in.inbox.message` | in | event | live | beta | - | Inbox message |
| `in.instance.event` | in | event | live | beta | - | Instance event |
| `in.interp.note` | in | event | live | beta | - | Interpreter note |
| `in.run.event` | in | event | live | beta | - | Run event |
| `in.run.state` | in | state | state | beta | - | Runs state |
| `in.schedule.tick` | in | event | live | beta | - | Schedule tick |
| `in.session.metrics` | in | event | live | beta | - | Session metrics |
| `in.session.question` | in | event | live | beta | - | Session question |
| `in.session.state` | in | event | live | beta | - | Session state |
| `in.sessions.snapshot` | in | state | state | beta | - | Sessions snapshot |
| `in.telegram.update` | in | event | live | beta | - | Telegram update |
| `in.tickets.change` | in | event | live | beta | - | Tickets change |
| `in.transcript.error` | in | event | live | beta | - | Transcript error |
| `in.vault.note` | in | event | live | beta | - | Vault note |
| `in.web.action` | in | event | live | beta | - | Web action |
| `out.automation.run` | out | call | call | beta | automation | Run automation |
| `out.egress.set-level` | out | call | call | beta | egress | Set egress level (dangerous) |
| `out.event.append` | out | call | call | beta | eventlog | Append event |
| `out.fs.write` | out | call | call | beta | - | Write file (dangerous) |
| `out.http.request` | out | call | call | beta | - | External HTTP request (dangerous) |
| `out.instance.finish` | out | call | call | beta | instances | Finish instance |
| `out.instance.request` | out | call | call | beta | instances | Request instance |
| `out.notify.edit` | out | call | call | beta | telegram | Edit notification |
| `out.notify.keyboard` | out | call | call | beta | telegram, console | Notify keyboard |
| `out.notify.media` | out | call | call | beta | telegram | Send media |
| `out.notify.text` | out | call | call | beta | telegram, outbox, console | Send text notification |
| `out.notify.topic` | out | call | call | beta | telegram | Ensure topic |
| `out.notify.typing` | out | call | call | beta | telegram | Typing indicator |
| `out.session.action` | out | call | call | beta | actions | Run session action |
| `out.session.answer` | out | call | call | beta | harness | Answer question |
| `out.session.attach` | out | call | call | beta | harness | Attach file |
| `out.session.compact` | out | call | call | beta | actions | Compact session |
| `out.session.context` | out | call | call | beta | actions | Session context |
| `out.session.last` | out | call | call | beta | actions | Last reply |
| `out.session.send` | out | call | call | beta | harness | Send text to session |
| `out.session.spawn` | out | call | call | beta | harness | Spawn session |
| `out.session.stop` | out | call | call | beta | harness | Stop session |
| `out.shell.exec` | out | call | call | beta | - | Run shell command (dangerous) |
