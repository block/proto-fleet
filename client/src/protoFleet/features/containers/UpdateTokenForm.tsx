import { useRef, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { getErrorMessage } from "@/protoFleet/api/getErrorMessage";
import { useFrigateUpdateActions } from "@/protoFleet/api/useFrigateUpdates";
import { useHasPermission } from "@/protoFleet/store";
import Button, { sizes, variants } from "@/shared/components/Button";
import Input from "@/shared/components/Input";

export const UPDATE_TOKEN_NO_PERMISSION =
  "You can't save the update token, because you don't have permission to pair miners. Ask a user who has this permission to save it.";
const SAVE_FAILED =
  "Fleet couldn't save the update token. Make sure that both controllers are reachable, then try again. A container that a Fleet Node manages gets a new token only when it needs authentication.";

/**
 * One field for the update token of a container's controllers and one action to
 * save it. The token is never shown, and the field is cleared when it is sent.
 */
export default function UpdateTokenForm({
  deviceIdentifier,
  rejected,
  onSaved,
}: {
  deviceIdentifier: string;
  /** The controllers still refuse the caller after the last save. */
  rejected: boolean;
  onSaved: () => void;
}) {
  const canPair = useHasPermission("miner:pair");
  const { saveUpdateToken } = useFrigateUpdateActions();
  const [token, setToken] = useState("");
  // A new key gives an empty field: the input keeps its own value.
  const [fieldKey, setFieldKey] = useState(0);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string>();
  const inFlight = useRef(false);

  if (!canPair) {
    return (
      <p role="status" className="text-300 text-text-primary-70" data-testid="update-token-no-permission">
        {UPDATE_TOKEN_NO_PERMISSION}
      </p>
    );
  }

  const save = async () => {
    const value = token.trim();
    if (inFlight.current || !value) return;
    inFlight.current = true;
    setSaving(true);
    setError(undefined);
    setToken("");
    setFieldKey((key) => key + 1);
    try {
      if (await saveUpdateToken(deviceIdentifier, value)) {
        onSaved();
      } else {
        setError(SAVE_FAILED);
      }
    } catch (cause) {
      setError(
        ConnectError.from(cause).code === Code.PermissionDenied
          ? UPDATE_TOKEN_NO_PERMISSION
          : [SAVE_FAILED, getErrorMessage(cause, "")].filter(Boolean).join(" "),
      );
    } finally {
      inFlight.current = false;
      setSaving(false);
    }
  };

  return (
    <div className="flex flex-col gap-2" data-testid="update-token-form">
      {rejected ? (
        <p role="alert" className="text-300 text-intent-critical-text">
          The controllers didn't accept the saved token. Check the token, then save it again.
        </p>
      ) : null}
      <div className="flex items-start gap-2">
        <div className="grow">
          <Input
            key={fieldKey}
            id="frigate-update-token"
            label="Update token"
            type="password"
            hidePasswordToggle
            autoComplete="off"
            disabled={saving}
            onChange={setToken}
          />
        </div>
        <Button
          variant={variants.secondary}
          size={sizes.base}
          text={saving ? "Saving…" : "Save token"}
          onClick={() => void save()}
          disabled={saving || !token.trim()}
        />
      </div>
      {error ? (
        <p role="alert" className="text-300 text-intent-critical-text">
          {error}
        </p>
      ) : null}
    </div>
  );
}
