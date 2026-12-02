package main

import (
	"net/http"
	"slices"

	"google.golang.org/grpc/codes"
)

// PLC alarms can latch and sound the buzzer in the simulator. Mute silences
// the buzzer. Reset clears only PLC alarms whose conditions have cleared.
// Component alarms follow their reported fault bits.

const (
	severityWarning  = "SEVERITY_WARNING"
	severityCritical = "SEVERITY_CRITICAL"
)

type simulatedPlantAlarm struct {
	ID          string
	Name        string
	Scope       string
	Severity    string
	ComponentID string
	// ConditionPresent is true while the cause persists. A latched alarm whose
	// condition has cleared stays active until reset.
	ConditionPresent bool
}

type plantAlarm struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Scope       string `json:"scope,omitempty"`
	Severity    string `json:"severity"`
	ComponentID string `json:"componentId,omitempty"`
}

// demoPlantAlarms seeds one latched warning whose cause has cleared and one
// critical alarm whose cause is still present.
func demoPlantAlarms() []simulatedPlantAlarm {
	return []simulatedPlantAlarm{
		{ID: "coolant-low-pressure", Name: "Coolant low pressure", Scope: "plant", Severity: severityWarning, ComponentID: "coolant-pump"},
		{ID: "tank-b-outlet-over-temperature", Name: "Tank B outlet over temperature", Scope: "plant", Severity: severityCritical, ComponentID: "tank-b", ConditionPresent: true},
	}
}

func (s *ContainerState) plantAlarmsDTO() []plantAlarm {
	out := make([]plantAlarm, 0, len(s.plantAlarms))
	for _, alarm := range s.plantAlarms {
		out = append(out, plantAlarm{ID: alarm.ID, Name: alarm.Name, Scope: alarm.Scope, Severity: alarm.Severity, ComponentID: alarm.ComponentID})
	}
	return out
}

func (s *ContainerState) criticalAlarmActive() bool {
	return slices.ContainsFunc(s.plantAlarms, func(alarm simulatedPlantAlarm) bool { return alarm.Severity == severityCritical })
}

// muteContainerAlarm silences the buzzer. Alarms stay active.
func (s *ContainerState) muteContainerAlarm() error {
	s.buzzerActive = false
	return nil
}

// resetContainerAlarm clears latched alarms whose condition has cleared. Hardware
// that clears alarm bits only with their conditions (the real CT1) does not offer it.
func (s *ContainerState) resetContainerAlarm() error {
	if s.Config.AlarmResetUnsupported {
		return &apiError{http.StatusNotImplemented, codes.Unimplemented, "alarm reset is not supported by this controller: alarms clear when their cause clears"}
	}
	s.plantAlarms = slices.DeleteFunc(s.plantAlarms, func(alarm simulatedPlantAlarm) bool {
		if alarm.ConditionPresent {
			return false
		}
		s.recordPlantAlarmEvent(s.observedAt, plantAlarmCategory, alarm, false, new(true))
		return true
	})
	if len(s.plantAlarms) == 0 {
		s.buzzerActive = false
	}
	return nil
}
