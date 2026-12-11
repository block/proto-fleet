// Shown under an efficiency chart that plots one or more derived values
// (see hasDerivedEfficiency).
const EfficiencyEstimateNote = () => (
  <p className="px-2 pt-2 text-200 text-text-primary-50" data-testid="efficiency-estimate-note">
    No efficiency reading for some intervals. Their values are estimates from total power and hashrate.
  </p>
);

export default EfficiencyEstimateNote;
