package container

// seccomp.go — seccomp-профиль контейнерных сессий (аудит
// beta F1/F2/F3). Профиль подаётся как файл на хосте: docker CLI при
// `docker run` передаёт его содержимое демону.
//
// Модель: defaultAction ALLOW + точечный deny LPE-enabler'ов. Проверено
// живьём на Docker Desktop (linuxkit 6.10.14): Seccomp:2, unshare →
// EPERM, node/npm/claude работают. clone/clone3 НЕ блокируем — ломает
// создание процессов.

// SeccompProfileName — имя файла профиля в state-каталоге сессии.
const SeccompProfileName = "seccomp.json"

// SeccompProfile — содержимое профиля (JSON для runc/kernel).
// Деним стандартные звенья kernel-LPE: user namespaces (root-in-userns),
// eBPF, io_uring, keyctl, userfaultfd, perf. Остальная syscall-поверхность
// нужна агенту (node/npm/git).
const SeccompProfile = `{
  "defaultAction": "SCMP_ACT_ALLOW",
  "syscalls": [
    {
      "names": ["unshare", "bpf", "io_uring_setup", "io_uring_enter", "io_uring_register", "keyctl", "userfaultfd", "perf_event_open"],
      "action": "SCMP_ACT_ERRNO",
      "args": []
    }
  ]
}
`
