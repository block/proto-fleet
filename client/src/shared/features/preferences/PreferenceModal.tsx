import { type ReactNode } from "react";
import clsx from "clsx";

import { variants } from "@/shared/components/Button";
import Modal from "@/shared/components/Modal";
import SelectRow from "@/shared/components/SelectRow";
import { selectTypes } from "@/shared/constants";

export interface PreferenceOption<T extends string> {
  value: T;
  text: string;
  prefixIcon?: ReactNode;
  testId?: string;
}

interface PreferenceModalProps<T extends string> {
  /** The name of the preference. It is also the accessible name of the dialog. */
  title: string;
  options: PreferenceOption<T>[];
  value: T;
  /** Receives the option that the user selects. The selection applies at once. */
  onChange: (value: T) => void;
  onClickDone: () => void;
}

/** A modal in which the user selects one value of a preference from a list. */
const PreferenceModal = <T extends string>({
  title,
  options,
  value,
  onChange,
  onClickDone,
}: PreferenceModalProps<T>) => (
  <Modal
    title={title}
    dialogLabel={title}
    manageFocus
    onDismiss={onClickDone}
    buttons={[{ text: "Done", onClick: onClickDone, variant: variants.secondary }]}
    divider={false}
  >
    <div className="mt-6 flex flex-col gap-4">
      {options.map((option) => (
        <SelectRow
          key={option.value}
          id={option.value}
          text={option.text}
          isSelected={value === option.value}
          onChange={(_, isSelected) => {
            if (isSelected) onChange(option.value);
          }}
          divider={false}
          className={clsx("border-1 border-border-5", { "border-border-20": value === option.value })}
          prefixIcon={option.prefixIcon}
          type={selectTypes.radio}
          data-testid={option.testId}
        />
      ))}
    </div>
  </Modal>
);

export default PreferenceModal;
