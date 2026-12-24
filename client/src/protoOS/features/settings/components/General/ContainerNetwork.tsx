import SettingsRow from "../SettingsRow";
import { useNetworkInfo } from "@/protoOS/api";
import { INACTIVE_PLACEHOLDER } from "@/shared/constants";

const ContainerNetwork = () => {
  const { data, error } = useNetworkInfo({ poll: false });
  const rows = [
    ["Network connection", data?.dhcp === undefined ? undefined : data.dhcp ? "DHCP (Automatic)" : "Static"],
    ["IP Address", data?.ipAddress],
    ["Subnet Mask", data?.netmask],
    ["Gateway", data?.gateway],
  ];

  return (
    <section className="mb-10" aria-labelledby="container-network-heading">
      <h3 id="container-network-heading" className="mb-2 text-heading-100">
        Network
      </h3>
      {rows.map(([label, value]) => (
        <SettingsRow key={label} label={label}>
          {error ? INACTIVE_PLACEHOLDER : value || INACTIVE_PLACEHOLDER}
        </SettingsRow>
      ))}
    </section>
  );
};

export default ContainerNetwork;
