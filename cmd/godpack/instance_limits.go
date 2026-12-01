package main

// instance_limits.go — лимит активных детей (delegate v1).
// `instance.max_active`: nil → дефолт 8; -1 → без лимита; 0 → детям
// нельзя; N>0 → максимум N активных (requested|creating|active).

import (
	"fmt"

	"github.com/MaximShalankin/godpack/internal/instances"
)

// instanceActiveCount — сколько детей проекта сейчас «в работе»
// (excludeID — не считать саму заявку, которую создаёт воркер).
func instanceActiveCount(svc *instances.Service, project, excludeID string) (int, error) {
	st, err := svc.List(project)
	if err != nil {
		return 0, err
	}
	n := 0
	for id, in := range st.Instances {
		if id == excludeID {
			continue
		}
		switch in.Status {
		case instances.StatusRequested, instances.StatusCreating, instances.StatusActive:
			n++
		}
	}
	return n, nil
}

// checkInstanceCapacity — отказ, если лимит детей исчерпан/запрещён.
func checkInstanceCapacity(cfg *Config, svc *instances.Service, project string) error {
	return checkInstanceCapacityExcluding(cfg, svc, project, "")
}

// checkInstanceCapacityExcluding — то же с исключением заявки из подсчёта.
func checkInstanceCapacityExcluding(cfg *Config, svc *instances.Service, project, excludeID string) error {
	limit := cfg.InstanceMaxActive()
	if limit < 0 {
		return nil
	}
	n, err := instanceActiveCount(svc, project, excludeID)
	if err != nil {
		return err
	}
	if n < limit {
		return nil
	}
	if limit == 0 {
		return fmt.Errorf("создание детей запрещено (instance.max_active=0; -1 — без лимита)")
	}
	return fmt.Errorf("лимит активных детей проекта %s: %d/%d (instance.max_active; 0 — запрет, -1 — без лимита)", project, n, limit)
}
