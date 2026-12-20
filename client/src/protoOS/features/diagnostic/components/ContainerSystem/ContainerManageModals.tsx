import { useState } from "react";
import type { ContainerSettings } from "@/protoOS/api/adapters/types";
import { variants } from "@/shared/components/Button";
import Input from "@/shared/components/Input";
import Modal from "@/shared/components/Modal";
import SegmentedControl from "@/shared/components/SegmentedControl";

export type Setpoint = ContainerSettings["setpoints"][number];

const numericInput = (value: string) => value.replace(/[^0-9.-]/g, "");
/** The manage modals share the width of the former dry cooler settings modal. */
const MANAGE_MODAL_WIDTH = "tablet:w-[min(calc(100vw-(--spacing(4))),728px)]";

interface SetpointManageModalProps {
  title: string;
  item: Setpoint;
  label: string;
  initialValue: string;
  error?: string;
  pending: boolean;
  onChange: () => void;
  onSave: (text: string) => Promise<boolean>;
  onDismiss: () => void;
}

/** Edits one setpoint; the write and re-read happen through the host's save queue. */
export function SetpointManageModal({
  title,
  item,
  label,
  initialValue,
  error,
  pending,
  onChange,
  onSave,
  onDismiss,
}: SetpointManageModalProps) {
  const [draft, setDraft] = useState(initialValue);
  const save = async () => {
    if (await onSave(draft)) onDismiss();
  };
  const button = {
    text: "Save",
    variant: variants.primary,
    loading: pending,
    dismissModalOnClick: false,
    onClick: () => void save(),
  };
  return (
    <Modal
      open
      manageFocus
      title={title}
      dialogLabel={title}
      divider={false}
      onDismiss={pending ? undefined : onDismiss}
      buttons={[button]}
      phoneFooterButtons={[button]}
      surfaceClassName={MANAGE_MODAL_WIDTH}
    >
      <div className="space-y-8 text-text-primary">
        <Input
          id={`manage-${item.name}`}
          label={label}
          initValue={draft}
          inputMode="decimal"
          sanitize={numericInput}
          disabled={pending}
          error={error}
          onChange={(value) => {
            setDraft(value);
            onChange();
          }}
          onKeyDown={(key) => {
            if (key === "Enter") void save();
          }}
        />
      </div>
    </Modal>
  );
}

interface DryCoolerManageModalProps {
  initialAuto: boolean;
  /** The setpoint each mode uses, when the controller offers it. */
  setpoints: { auto?: Setpoint; manual?: Setpoint };
  initialValues: Record<string, string>;
  labelFor: (item: Setpoint) => string;
  errors: Record<string, string | undefined>;
  pending: boolean;
  hold?: string;
  onChange: (name: string) => void;
  onSave: (auto: boolean, item: Setpoint | undefined, text: string | undefined) => Promise<boolean>;
  onDismiss: () => void;
}

/** Picks the dry cooler mode and the setting that mode uses; the setting is written before the mode. */
export function DryCoolerManageModal({
  initialAuto,
  setpoints,
  initialValues,
  labelFor,
  errors,
  pending,
  hold,
  onChange,
  onSave,
  onDismiss,
}: DryCoolerManageModalProps) {
  const [auto, setAuto] = useState(initialAuto);
  const [drafts, setDrafts] = useState(initialValues);
  const item = auto ? setpoints.auto : setpoints.manual;
  const save = async () => {
    if (await onSave(auto, item, item ? drafts[item.name] : undefined)) onDismiss();
  };
  const button = {
    text: "Save",
    variant: variants.primary,
    loading: pending,
    dismissModalOnClick: false,
    onClick: () => void save(),
  };
  const title = "Manage dry cooler settings";
  const field = item ? (
    <Input
      key={item.name}
      id={`manage-${item.name}`}
      label={labelFor(item)}
      initValue={drafts[item.name] ?? ""}
      inputMode="decimal"
      sanitize={numericInput}
      disabled={pending}
      error={errors[item.name]}
      tooltip={auto ? { body: "The dry cooler automatically adjusts to maintain this inlet temperature." } : undefined}
      onChange={(value) => {
        setDrafts((previous) => ({ ...previous, [item.name]: value }));
        onChange(item.name);
      }}
      onKeyDown={(key) => {
        if (key === "Enter") void save();
      }}
    />
  ) : null;
  return (
    <Modal
      open
      manageFocus
      title={title}
      dialogLabel={title}
      divider={false}
      onDismiss={pending ? undefined : onDismiss}
      buttons={[button]}
      phoneFooterButtons={[button]}
      surfaceClassName={MANAGE_MODAL_WIDTH}
    >
      <div className="space-y-8 text-text-primary">
        {hold ? <p className="text-200 text-text-primary-70">{hold}</p> : null}
        <fieldset disabled={pending}>
          <legend className="mb-3 text-emphasis-300">Mode</legend>
          <SegmentedControl
            segments={[
              { key: "auto", title: "Auto" },
              { key: "manual", title: "Manual" },
            ]}
            initialSegmentKey={initialAuto ? "auto" : "manual"}
            onSelect={(key) => {
              setAuto(key === "auto");
              onChange("dry_cooler_auto");
            }}
          />
          {errors.dry_cooler_auto ? (
            <p role="alert" className="mt-3 text-200 text-text-critical">
              {errors.dry_cooler_auto}
            </p>
          ) : null}
        </fieldset>
        {auto && field ? (
          <div>
            <div className="mb-3 text-emphasis-300">Inlet temperature settings</div>
            {field}
          </div>
        ) : (
          field
        )}
      </div>
    </Modal>
  );
}
