package tracking

import (
	"regexp"
	"strings"
)

// ShopwareVersionLookup holds one optional background lookup result.
type ShopwareVersionLookup <-chan string

// Ready consumes the version if available, without waiting for filesystem I/O.
func (lookup ShopwareVersionLookup) Ready() string {
	select {
	case version := <-lookup:
		return version
	default:
		return ""
	}
}

// StartShopwareVersion starts a best-effort lookup for eligible project
// commands. The lookup returns the Shopware version of the project.
func StartShopwareVersion(commandName string, lookup func() string) ShopwareVersionLookup {
	if !strings.HasPrefix(commandName, "project.") || commandName == "project.create" || !enabled() {
		return nil
	}
	result := make(chan string, 1)
	go func() {
		// Buffer the result so finishing never depends on a consumer.
		result <- lookup()
	}()
	return result
}

// Keep arbitrary development branch names out of telemetry.
var shopwareVersionPattern = regexp.MustCompile(`^(\d+\.\d+\.\d+\.\d+(-rc\d+)?|dev-trunk)$`)

// ReportableShopwareVersion returns version if it is a release, a release
// candidate or dev-trunk, and "" for anything else, such as other development
// branches.
func ReportableShopwareVersion(version string) string {
	if !shopwareVersionPattern.MatchString(version) {
		return ""
	}
	return version
}
