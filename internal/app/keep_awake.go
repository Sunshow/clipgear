package app

import (
	"errors"
	stdsync "sync"

	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

var (
	errKeepAwakeDisabled     = errors.New("阻止休眠功能未启用，请先在偏好设置中开启")
	errKeepAwakeNotSupported = errors.New("当前平台不支持阻止休眠")
)

func normalizeKeepAwakeMode(mode string) string {
	if mode == model.KeepAwakeModeSystem {
		return model.KeepAwakeModeSystem
	}
	return model.KeepAwakeModeDisplay
}

type KeepAwakeManager struct {
	cfgMgr    config.Manager
	inhibitor platform.SleepInhibitor
	emitter   history.EventEmitter

	mu          stdsync.Mutex
	active      bool
	appliedMode string
	onChange    func(model.KeepAwakeStatus)
}

func NewKeepAwakeManager(
	cfgMgr config.Manager,
	inhibitor platform.SleepInhibitor,
	emitter history.EventEmitter,
) *KeepAwakeManager {
	return &KeepAwakeManager{
		cfgMgr:    cfgMgr,
		inhibitor: inhibitor,
		emitter:   emitter,
	}
}

func (m *KeepAwakeManager) SetOnChange(fn func(model.KeepAwakeStatus)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

func (m *KeepAwakeManager) currentMode() string {
	if m != nil && m.cfgMgr != nil {
		return normalizeKeepAwakeMode(m.cfgMgr.Get().KeepAwakeMode)
	}
	return model.KeepAwakeModeDisplay
}

func (m *KeepAwakeManager) GetStatus() model.KeepAwakeStatus {
	if m == nil {
		return model.KeepAwakeStatus{
			Active: false,
			Mode:   model.KeepAwakeModeDisplay,
		}
	}
	mode := m.currentMode()
	m.mu.Lock()
	active := m.active
	m.mu.Unlock()
	return model.KeepAwakeStatus{
		Active: active,
		Mode:   mode,
	}
}

func (m *KeepAwakeManager) setActiveLocked(active bool) (model.KeepAwakeStatus, func(), error) {
	cfg := config.DefaultConfig()
	if m.cfgMgr != nil {
		cfg = m.cfgMgr.Get()
	}
	mode := normalizeKeepAwakeMode(cfg.KeepAwakeMode)

	if m.inhibitor == nil {
		return model.KeepAwakeStatus{Active: false, Mode: mode}, nil, errKeepAwakeNotSupported
	}
	if active && m.cfgMgr != nil && !cfg.KeepAwakeEnabled {
		return model.KeepAwakeStatus{Active: m.active, Mode: mode}, nil, errKeepAwakeDisabled
	}

	if err := m.inhibitor.SetPreventSleep(active, mode == model.KeepAwakeModeDisplay); err != nil {
		return model.KeepAwakeStatus{Active: m.active, Mode: mode}, nil, err
	}

	m.active = active
	if active {
		m.appliedMode = mode
	} else {
		m.appliedMode = ""
	}
	st := model.KeepAwakeStatus{
		Active: active,
		Mode:   mode,
	}
	onChange := m.onChange
	emitter := m.emitter
	notify := func() {
		if onChange != nil {
			onChange(st)
		}
		if emitter != nil {
			emitter.Emit("keepawake:status", st)
		}
	}
	return st, notify, nil
}

func (m *KeepAwakeManager) SetActive(active bool) (model.KeepAwakeStatus, error) {
	if m == nil {
		return model.KeepAwakeStatus{Active: false, Mode: model.KeepAwakeModeDisplay}, errKeepAwakeNotSupported
	}
	m.mu.Lock()
	st, notify, err := m.setActiveLocked(active)
	m.mu.Unlock()
	if notify != nil {
		notify()
	}
	return st, err
}

func (m *KeepAwakeManager) Toggle() (model.KeepAwakeStatus, error) {
	if m == nil {
		return model.KeepAwakeStatus{Active: false, Mode: model.KeepAwakeModeDisplay}, errKeepAwakeNotSupported
	}
	m.mu.Lock()
	st, notify, err := m.setActiveLocked(!m.active)
	m.mu.Unlock()
	if notify != nil {
		notify()
	}
	return st, err
}

func (m *KeepAwakeManager) SyncWithConfig(cfg config.AppConfig) {
	if m == nil {
		return
	}
	mode := normalizeKeepAwakeMode(cfg.KeepAwakeMode)

	m.mu.Lock()
	var notify func()
	if !cfg.KeepAwakeEnabled {
		if m.active {
			if m.inhibitor != nil {
				_ = m.inhibitor.SetPreventSleep(false, false)
			}
			m.active = false
			m.appliedMode = ""
			st := model.KeepAwakeStatus{Active: false, Mode: mode}
			onChange := m.onChange
			emitter := m.emitter
			notify = func() {
				if onChange != nil {
					onChange(st)
				}
				if emitter != nil {
					emitter.Emit("keepawake:status", st)
				}
			}
		}
	} else if m.active && m.appliedMode != mode {
		if m.inhibitor == nil || m.inhibitor.SetPreventSleep(true, mode == model.KeepAwakeModeDisplay) == nil {
			m.appliedMode = mode
			st := model.KeepAwakeStatus{Active: true, Mode: mode}
			onChange := m.onChange
			emitter := m.emitter
			notify = func() {
				if onChange != nil {
					onChange(st)
				}
				if emitter != nil {
					emitter.Emit("keepawake:status", st)
				}
			}
		}
	}
	m.mu.Unlock()

	if notify != nil {
		notify()
	}
}

func (m *KeepAwakeManager) Shutdown() {
	if m == nil {
		return
	}
	m.mu.Lock()
	wasActive := m.active
	m.active = false
	m.appliedMode = ""
	inh := m.inhibitor
	m.mu.Unlock()

	if wasActive && inh != nil {
		_ = inh.SetPreventSleep(false, false)
	}
}
