import { useId } from "react";
import clsx from "clsx";

import SelectRow, { SelectRowProps } from "./SelectRow";
import { SelectType, selectTypes } from "@/shared/constants";

interface SelectRows extends Omit<SelectRowProps, "onChange" | "type"> {
  id: string;
}

interface SelectRowListProps {
  "aria-labelledby"?: string;
  className?: string;
  onChange: (id: string, isSelected: boolean) => void;
  selectRows: SelectRows[];
  type: SelectType;
}

const SelectRowList = ({
  "aria-labelledby": labelledBy,
  className,
  onChange,
  selectRows,
  type,
}: SelectRowListProps) => {
  const name = useId();
  return (
    <div
      role={type === selectTypes.radio ? "radiogroup" : "group"}
      aria-labelledby={labelledBy}
      className={clsx(className)}
    >
      {selectRows.map((selectRow, index) => {
        const handleChange = (isSelected: boolean) => {
          onChange(selectRow.id, isSelected);
        };

        return (
          <div key={selectRow.id}>
            <SelectRow
              subtext={selectRow.subtext}
              text={selectRow.text}
              sideText={selectRow.sideText}
              data-testid={selectRow["data-testid"]}
              disabled={selectRow.disabled}
              isSelected={selectRow.isSelected}
              name={name}
              onChange={handleChange}
              prefixIcon={selectRow.prefixIcon}
              type={type}
            />
            {/* Add divider line after each row except the last */}
            {index < selectRows.length - 1 ? <div className="h-[0.5px] bg-border-10" /> : null}
          </div>
        );
      })}
    </div>
  );
};

export default SelectRowList;
