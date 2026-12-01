// instance.go — модель automation type=instance (slice 1).
// Здесь только контракт и дефолты; runtime создания child — после 0.1.
package automation

import (
	"fmt"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

const (
	InstanceMergeReview  = "review"
	InstanceMergeAuto    = "auto"
	InstanceMergeDiscard = "discard"

	InstanceTopicNone      = "none"
	InstanceTopicChild     = "child"
	InstanceTopicOnFailure = "on-failure"

	InstanceStreamOff     = "off"
	InstanceStreamSummary = "summary"
	InstanceStreamLive    = "live"

	InstanceNotifyNone   = "none"
	InstanceNotifyParent = "parent"
	InstanceNotifyChild  = "child"
	InstanceNotifyBoth   = "both"

	InstancePermissionsGated   = "gated"
	InstancePermissionsInherit = "inherit"
	InstancePermissionsFull    = "full"

	InstanceReuseNew      = "new"
	InstanceReuseSameTask = "same-task"
	InstanceReuseReset    = "reset"
	InstanceReuseKill     = "kill"

	InstanceIfRunningSkip  = "skip"
	InstanceIfRunningQueue = "queue"

	DefaultInstanceRetentionDays = 7
	DefaultInstanceMaxAgeHours   = 24
	DefaultInstanceMaxReuseRuns  = 5
)

var (
	InstanceMergeValues  = []string{InstanceMergeReview, InstanceMergeAuto, InstanceMergeDiscard}
	InstanceTopicValues  = []string{InstanceTopicNone, InstanceTopicChild, InstanceTopicOnFailure}
	InstanceStreamValues = []string{InstanceStreamOff, InstanceStreamSummary, InstanceStreamLive}
	InstanceNotifyValues = []string{InstanceNotifyNone, InstanceNotifyParent, InstanceNotifyChild, InstanceNotifyBoth}
	InstancePermValues   = []string{InstancePermissionsGated, InstancePermissionsInherit, InstancePermissionsFull}
	InstanceReuseValues  = []string{InstanceReuseNew, InstanceReuseSameTask, InstanceReuseReset, InstanceReuseKill}
	InstanceIfRunValues  = []string{InstanceIfRunningSkip, InstanceIfRunningQueue}
	instanceImportValues = map[string]bool{"vault": true, "tickets": true, "all": true}
)

// Effective* — дефолты instance-полей. Пустая строка в конфиге = дефолт;
// nil-указатели тоже дают дефолт. Runtime/схема используют одни и те же
// значения, чтобы не расходиться с валидацией.
func EffectiveInstanceMerge(a *tconfig.AutomationAction) string {
	if a == nil || strings.TrimSpace(a.Merge) == "" {
		return InstanceMergeReview
	}
	return a.Merge
}

func EffectiveInstanceTopic(a *tconfig.AutomationAction) string {
	if a == nil || strings.TrimSpace(a.Topic) == "" {
		return InstanceTopicNone
	}
	return a.Topic
}

func EffectiveInstanceStream(a *tconfig.AutomationAction) string {
	if a == nil || strings.TrimSpace(a.Stream) == "" {
		return InstanceStreamOff
	}
	return a.Stream
}

func EffectiveInstanceNotify(a *tconfig.AutomationAction) string {
	if a == nil || strings.TrimSpace(a.Notify) == "" {
		return InstanceNotifyNone
	}
	return a.Notify
}

func EffectiveInstancePermissions(a *tconfig.AutomationAction) string {
	if a == nil || strings.TrimSpace(a.Permissions) == "" {
		return InstancePermissionsGated
	}
	return a.Permissions
}

func EffectiveInstanceReuse(a *tconfig.AutomationAction) string {
	if a == nil || strings.TrimSpace(a.Reuse) == "" {
		return InstanceReuseNew
	}
	return a.Reuse
}

func EffectiveInstanceIfRunning(a *tconfig.AutomationAction) string {
	if a == nil || strings.TrimSpace(a.IfRunning) == "" {
		return InstanceIfRunningSkip
	}
	return a.IfRunning
}

func EffectiveInstanceKeepOnFailure(a *tconfig.AutomationAction) bool {
	if a == nil || a.KeepOnFailure == nil {
		return true
	}
	return *a.KeepOnFailure
}

func EffectiveInstanceResetForce(a *tconfig.AutomationAction) bool {
	return a != nil && a.ResetForce != nil && *a.ResetForce
}

func EffectiveInstanceRetentionDays(a *tconfig.AutomationAction) int {
	if a == nil || a.RetentionDays == nil {
		return DefaultInstanceRetentionDays
	}
	return *a.RetentionDays
}

func EffectiveInstanceMaxAgeHours(a *tconfig.AutomationAction) int {
	if a == nil || a.MaxAgeHours == nil {
		return DefaultInstanceMaxAgeHours
	}
	return *a.MaxAgeHours
}

func EffectiveInstanceMaxReuseRuns(a *tconfig.AutomationAction) int {
	if a == nil || a.MaxReuseRuns == nil {
		return DefaultInstanceMaxReuseRuns
	}
	return *a.MaxReuseRuns
}

// instanceProblems — валидация полей type=instance. Вызывается из Problems.
func instanceProblems(a *tconfig.AutomationAction) []string {
	var probs []string
	add := func(format string, args ...interface{}) {
		probs = append(probs, fmt.Sprintf(format, args...))
	}
	if a == nil {
		return []string{"action не задан"}
	}
	if a.Workdir != "" {
		add("action.workdir не используется для instance (child создаётся из session.path)")
	}
	if a.IfMissing != "" {
		add("action.if_missing не используется для instance")
	}
	checkEnum := func(field, value string, allowed []string, def string) {
		if value == "" {
			return
		}
		for _, v := range allowed {
			if value == v {
				return
			}
		}
		add("action.%s=%q: допустимо %s (дефолт %s)", field, value, strings.Join(allowed, "|"), def)
	}
	checkEnum("merge", a.Merge, InstanceMergeValues, InstanceMergeReview)
	checkEnum("topic", a.Topic, InstanceTopicValues, InstanceTopicNone)
	checkEnum("stream", a.Stream, InstanceStreamValues, InstanceStreamOff)
	checkEnum("notify", a.Notify, InstanceNotifyValues, InstanceNotifyNone)
	checkEnum("permissions", a.Permissions, InstancePermValues, InstancePermissionsGated)
	checkEnum("reuse", a.Reuse, InstanceReuseValues, InstanceReuseNew)
	checkEnum("if_running", a.IfRunning, InstanceIfRunValues, InstanceIfRunningSkip)

	importAll := false
	importOther := false
	seen := map[string]bool{}
	for _, item := range a.Import {
		if !instanceImportValues[item] {
			add("action.import: неизвестное значение %q (vault|tickets|all)", item)
			continue
		}
		if seen[item] {
			add("action.import: дубль %q", item)
		}
		seen[item] = true
		if item == "all" {
			importAll = true
		} else {
			importOther = true
		}
	}
	if importAll && importOther {
		add("action.import: \"all\" нельзя смешивать с vault/tickets")
	}

	if a.MaxTokens == nil {
		add("action.max_tokens обязателен для instance (cost guard; 0 = без лимита)")
	} else if *a.MaxTokens < 0 {
		add("action.max_tokens должен быть >= 0")
	}
	if a.RetentionDays != nil && *a.RetentionDays < 0 {
		add("action.retention_days должен быть >= 0")
	}
	if a.MaxAgeHours != nil && *a.MaxAgeHours < 0 {
		add("action.max_age_hours должен быть >= 0")
	}
	if a.MaxReuseRuns != nil && *a.MaxReuseRuns < 0 {
		add("action.max_reuse_runs должен быть >= 0")
	}
	return probs
}
