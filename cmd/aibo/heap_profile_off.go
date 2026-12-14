//go:build !memprof

package main

import (
	"github.com/chldu2000/aibo/internal/agent"
	"github.com/chldu2000/aibo/internal/memprof"
)

// profilingBuild is set in builds with the memprof tag, which may start
// the diagnostic listener and run the memory scenarios. This one does
// neither.
const profilingBuild = false

// scenarioEnv names the scenarios to run; this build runs none.
const scenarioEnv = "AIBO_MEMPROF_SCENARIO"

func scenarioGC() string { return "" }

// isolatedProfile is never set here: aibo keeps to one instance.
func isolatedProfile() bool { return false }

// scenarioAgents replaces the Agents in a scenario run; none here.
func scenarioAgents() []agent.Agent { return nil }

func (a *app) runScenarios(*memprof.Session) {}

func markColdStart(*memprof.Session) {}
