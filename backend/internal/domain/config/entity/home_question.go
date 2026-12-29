package entity

import "time"

// HomeQuestion 以数组顺序保存在 items 中。
type HomeQuestion struct {
	Text    string `json:"text"`
	Icon    string `json:"icon"`
	Enabled bool   `json:"enabled"`
}

// HomeQuestionConfig 的 DepartmentID 为 nil 表示全院配置。
type HomeQuestionConfig struct {
	OriginalDefaults bool
	DepartmentID     *int64
	Items            []HomeQuestion
	UpdatedAt        time.Time
}
