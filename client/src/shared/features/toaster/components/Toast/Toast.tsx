import { motion, useIsPresent } from "motion/react";
import { useEffect, useRef } from "react";
import clsx from "clsx";

import { defaultTtl, STATUSES } from "../../constants";
import { type ToastProps } from "../../types";
import { Alert, Dismiss, Success } from "@/shared/assets/icons";
import { iconSizes } from "@/shared/assets/icons/constants";

import Button from "@/shared/components/Button";
import ProgressCircular from "@/shared/components/ProgressCircular";
import useCssVariable from "@/shared/hooks/useCssVariable";
import { cubicBezierValues } from "@/shared/utils/cssUtils";

// we need to add a little extra padding on the bottom of the toast
// so that when hovered the gaps between them are still part of the
// parent hover target.  We translate down to compensate
const extraPaddingForHover = 15;
const initialTranslateY = 20;

const Toast = ({ message, onClose, status, index, numToasts, ttl = defaultTtl, actions }: ToastProps) => {
  const isPresent = useIsPresent();
  // Screen readers need a mounted live region. Avoid a second announcement
  // when Strict Mode repeats the effect or only the toast controls change.
  const messageRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const region = messageRef.current;
    if (region && region.textContent !== message) region.textContent = message;
  }, [message]);
  // If Toast is used outside of toaster and we don't have index or numToasts
  // we just assume it's on top with no stacking transform applied.
  const stackOffset = index !== undefined && numToasts !== undefined ? numToasts - index - 1 : 0;
  const scale = 1 - stackOffset * 0.07;
  const yOffset = stackOffset * -14;
  const hoverYOffset = stackOffset * -55;
  const onTop = index == undefined || numToasts == undefined || index + 1 == numToasts;

  const easeGentle = useCssVariable("--ease-gentle", cubicBezierValues);

  useEffect(() => {
    if (ttl !== false) {
      const toID = setTimeout(onClose, ttl);
      return () => {
        clearTimeout(toID);
      };
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ttl]);

  return (
    <motion.div
      aria-hidden={!isPresent || undefined}
      inert={!isPresent}
      style={{ pointerEvents: isPresent ? undefined : "none" }}
      className={`absolute right-0 bottom-0 pb-[${extraPaddingForHover}px]`}
      initial={{ opacity: 0, y: initialTranslateY + extraPaddingForHover }}
      animate={{ opacity: 1, scale: scale, y: yOffset + extraPaddingForHover }}
      exit={{
        opacity: 0,
        y: -initialTranslateY + yOffset + extraPaddingForHover,
      }}
      transition={{ duration: 0.3, ease: easeGentle }}
      variants={{ hover: { scale: 1, y: hoverYOffset + extraPaddingForHover } }}
    >
      <div
        className="w-100 max-w-[calc(100vw-1rem)] space-x-3 rounded-lg bg-surface-elevated-base p-3 shadow-100"
        data-testid="toast"
      >
        <div
          className={clsx(
            "flex items-center transition-opacity duration-200 group-hover:opacity-100",
            onTop ? "opacity-100" : "opacity-0",
          )}
        >
          <div className="flex grow items-center space-x-3 transition-opacity duration-300">
            {status === STATUSES.loading ? <ProgressCircular indeterminate /> : null}
            {status === STATUSES.success ? <Success className="text-intent-success-fill" /> : null}
            {status === STATUSES.error ? <Alert className="text-intent-critical-fill" /> : null}
            <div
              ref={messageRef}
              role={status === STATUSES.error ? "alert" : "status"}
              className="text-heading-100 text-text-primary"
            />
          </div>
          <button onClick={onClose} aria-label="Dismiss notification">
            <Dismiss className="text-text-primary-30" width={iconSizes.small} />
          </button>
        </div>
        {actions?.length ? (
          <div
            className={clsx("mt-3 flex flex-wrap gap-3", onTop ? "opacity-100" : "opacity-0 group-hover:opacity-100")}
          >
            {actions.map((action) => (
              <Button
                key={action.label}
                variant="textOnly"
                text={action.label}
                onClick={() => {
                  action.onClick();
                  onClose();
                }}
              />
            ))}
          </div>
        ) : null}
      </div>
    </motion.div>
  );
};

export default Toast;
