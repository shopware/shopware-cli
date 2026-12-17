package environment

// Setting names one editable value of an environment.
type Setting string

const (
	SettingName         Setting = "name"
	SettingURL          Setting = "url"
	SettingHost         Setting = "host"
	SettingDirectory    Setting = "directory"
	SettingUser         Setting = "user"
	SettingPort         Setting = "port"
	SettingIdentityFile Setting = "identity_file"
	SettingPHPBinary    Setting = "php_binary"
)
