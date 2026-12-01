package config

// transports.go — раздел transports конфига: входящие
// транспорты помимо Telegram. Пока один — mattermost (read-only вход,
// выкл по умолчанию). Токены — только локальный конфиг, не в репо.

// MattermostConfig — параметры MM-адаптера (стенд = значения
// по умолчанию для тестов; продакшн-инсталляция задаёт свои).
type MattermostConfig struct {
	URL     string `json:"url,omitempty"`     // например http://localhost:8065
	Token   string `json:"token,omitempty"`   // personal access token (секрет, не в репо)
	Team    string `json:"team,omitempty"`    // имя team (например godpack-test)
	Enabled bool   `json:"enabled,omitempty"` // выкл по умолчанию
	// DefaultChannel — канал по умолчанию для сессий без явного
	// MMChannel: имя канала в team.
	DefaultChannel string `json:"default_channel,omitempty"`
}

// TransportsConfig — контейнер транспортов.
type TransportsConfig struct {
	Mattermost MattermostConfig `json:"mattermost,omitempty"`
}
