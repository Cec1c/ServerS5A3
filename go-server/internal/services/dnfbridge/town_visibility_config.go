package dnfbridge

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

type townVisibilityOverride struct {
	Mode              *string `json:"mode"`
	Cap               *int    `json:"cap"`
	MoveMinIntervalMS *int32  `json:"move_min_interval_ms"`
}
type townVisibilityFile struct {
	mu       sync.Mutex
	path     string
	next     time.Time
	override townVisibilityOverride
}

// 容器内的环境变量只提供启动值。可选配置文件由运维原子替换，下一轮刷新时生效。
func (s *Service) townVisibilityConfig() townVisibilityConfig {
	cfg := townVisibilitySettings()
	path := os.Getenv("DNFBRIDGE_TOWN_VISIBILITY_CONFIG_FILE")
	if path == "" {
		return cfg
	}
	f := &s.visualConfig
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if f.path != path || !now.Before(f.next) {
		if f.path != path {
			f.override = townVisibilityOverride{}
		}
		f.path = path
		f.next = now.Add(time.Second)
		var v townVisibilityOverride
		data, err := os.ReadFile(path)
		if err == nil && json.Unmarshal(data, &v) == nil && (v.Mode == nil || *v.Mode == "off" || *v.Mode == "0" || *v.Mode == "shadow" || *v.Mode == "enforce") && (v.MoveMinIntervalMS == nil || *v.MoveMinIntervalMS >= 0) {
			f.override = v
		}
	}
	v := f.override
	if v.Mode != nil {
		cfg.mode = *v.Mode
		if cfg.mode == "0" {
			cfg.mode = "off"
		}
	}
	if v.Cap != nil {
		cfg.cap = *v.Cap
	}
	if v.MoveMinIntervalMS != nil {
		cfg.interval = time.Duration(*v.MoveMinIntervalMS) * time.Millisecond
	}
	return cfg
}
