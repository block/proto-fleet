package ct1

// A temperature outside the plausible range for its sensor kind cannot be a
// measurement, so it is reported as absent. The bounds are deliberately wide:
// they reject decode errors and disconnected-sensor values, and never a
// reading the hardware can produce. The ProtoOS client applies the same
// bounds in client/src/protoOS/store/utils/sensorReading.ts.
type temperatureBounds struct{ min, max float64 }

// Nothing in a container can be colder than the outdoor air around it, and
// the lowest air temperature recorded in any city is about -64 °C.
const minPlausibleTemperatureC = -65

var (
	// Dielectric coolant in tanks and plant piping, which runs far below its
	// boiling point.
	coolantTemperatureC = temperatureBounds{minPlausibleTemperatureC, 120}
	// Hashboard sensors and ASIC junctions. Silicon sensors read up to 150 °C.
	componentTemperatureC = temperatureBounds{minPlausibleTemperatureC, 150}
)

// plausible returns v when it is a finite reading within the bounds, else nil.
func (b temperatureBounds) plausible(v *float64) *float64 {
	if !finite(v) || *v < b.min || *v > b.max {
		return nil
	}
	return v
}
