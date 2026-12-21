package system

import (
	"slices"
	"strings"
)

// ciMarkerEnvVars are set by CI systems. Any value counts.
var ciMarkerEnvVars = []string{
	"GITHUB_ACTIONS",
	"GITLAB_CI",
	"JENKINS_URL",
	"BUILDKITE",
	"CIRCLECI",
	"DRONE",
	"TEAMCITY_VERSION",
	"TF_BUILD",
}

// CIEnvVars lists the variables that IsCIEnvironment and CIProvider read.
var CIEnvVars = slices.Concat([]string{"CI", "BITBUCKET_BUILD_NUMBER"}, ciMarkerEnvVars)

func IsCIEnvironment(getenv func(string) string) bool {
	if strings.EqualFold(getenv("CI"), "true") {
		return true
	}

	for _, envVar := range ciMarkerEnvVars {
		if getenv(envVar) != "" {
			return true
		}
	}

	return false
}

// CIProvider names the CI system of a run: github, gitlab, bitbucket, other, or "" outside CI.
func CIProvider(getenv func(string) string) string {
	switch {
	case getenv("GITHUB_ACTIONS") != "":
		return "github"
	case getenv("GITLAB_CI") != "":
		return "gitlab"
	case getenv("BITBUCKET_BUILD_NUMBER") != "":
		return "bitbucket"
	case IsCIEnvironment(getenv):
		return "other"
	default:
		return ""
	}
}
