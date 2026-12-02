package main

import "math"

// The module's three boards expose the same physical PSU snapshot.
type psuIdentity struct {
	Serial          string `json:"serial"`
	Vendor          string `json:"vendor"`
	Model           string `json:"model"`
	PsuType         string `json:"psuType"`
	Revision        string `json:"revision"`
	FirmwareVersion string `json:"firmwareVersion"`
}

type psuElectricalHealth struct {
	InputVoltage  float64 `json:"inputVoltage"`
	InputCurrent  float64 `json:"inputCurrent"`
	InputPower    float64 `json:"inputPower"`
	OutputVoltage float64 `json:"outputVoltage"`
	OutputCurrent float64 `json:"outputCurrent"`
	OutputPower   float64 `json:"outputPower"`
	SampleAgeMs   int     `json:"sampleAgeMs"`
}

type psuThermalHealth struct {
	InletTemperature       float64 `json:"inletTemperature"`
	SrHeatsinkTemperature  float64 `json:"srHeatsinkTemperature"`
	PfcHeatsinkTemperature float64 `json:"pfcHeatsinkTemperature"`
	OverTemperatureWarning bool    `json:"overTemperatureWarning"`
	OverTemperatureFault   bool    `json:"overTemperatureFault"`
	ThermalStateValid      bool    `json:"thermalStateValid"`
	TemperaturesAgeMs      int     `json:"temperaturesAgeMs"`
	ThermalStateAgeMs      int     `json:"thermalStateAgeMs"`
}

func (s *ContainerState) modulePsu(b *Hashboard) (psuIdentity, psuElectricalHealth, psuThermalHealth) {
	m := s.modulesByID[b.ModuleID]
	power, warning, valid := 0.0, false, true
	frameAt := s.boardSample(b).Timestamp
	age := 0
	for _, slot := range m.Slots {
		if slot.Board == nil {
			continue
		}
		sample := s.boardSample(slot.Board)
		// Board health carries the last PSU observation. Feed telemetry reports live load.
		power += sample.Power
		// Firmware reports PSU ages at the time of the board frame.
		age = max(age, int(frameAt.Sub(sample.Timestamp).Milliseconds()))
		valid = valid && sample.State != miningStateDisconnected
		warning = warning || (s.Config.DemoModuleStates && m.TankID == demoFaultTank && m.ID == demoAttentionModule && sample.State == miningStateError)
	}
	sample := s.boardSample(m.Slots[0].Board)
	inlet, sr, pfc := 29.0, 51.0, 45.0
	if power == 0 {
		decay := math.Exp(-math.Max(0, sample.Timestamp.Sub(sample.StateChangedAt).Seconds()) / 300)
		sr = 29 + (sr-29)*decay
		pfc = 29 + (pfc-29)*decay
	}
	variation := 2 * s.waveAt(sample.Timestamp, m.TankID*100+m.ID, 300)
	inlet += variation
	sr += variation
	pfc += variation
	if warning {
		inlet, sr, pfc = 80, 88, 85
	}
	electrical := psuElectricalHealth{
		InputVoltage: 480 + 5*s.waveAt(sample.Timestamp, 600, 300), InputPower: power / psuEfficiency,
		OutputVoltage: sample.Voltage, OutputPower: power, SampleAgeMs: age,
	}
	// Match ListPowerFeeds: balanced three-phase line current at unity power factor.
	// Frigate forwards measured PSU currents; this relationship is a simulator assumption.
	electrical.InputCurrent = electrical.InputPower / (math.Sqrt(3) * electrical.InputVoltage)
	if electrical.OutputVoltage > 0 {
		electrical.OutputCurrent = electrical.OutputPower / electrical.OutputVoltage
	}
	return psuIdentity{
			Serial: "PSU-" + b.ModuleID, Vendor: "Proto simulator", Model: "CT1 PSU", PsuType: "CT1",
			Revision: m.PSURevision, FirmwareVersion: m.PSUFirmwareVersion,
		}, electrical,
		psuThermalHealth{InletTemperature: inlet, SrHeatsinkTemperature: sr, PfcHeatsinkTemperature: pfc, OverTemperatureWarning: warning, ThermalStateValid: valid, TemperaturesAgeMs: age, ThermalStateAgeMs: age}
}
