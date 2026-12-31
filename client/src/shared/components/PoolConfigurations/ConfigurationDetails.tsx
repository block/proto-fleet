import type { ReactNode } from "react";
import { poolSlotLabel } from "./types";

interface PoolDetails {
  url: string;
  username: string;
  workerNaming?: string;
  hasPassword?: boolean;
}

export function ConfigurationPools({ pools }: { pools: ReadonlyArray<PoolDetails> }) {
  return (
    <div className="flex flex-col gap-6" data-dd-privacy="mask">
      {pools.map((pool, index) => {
        const label = poolSlotLabel(index);
        return (
          <div key={index} role="group" aria-label={label} className="flex flex-col gap-2 break-all">
            <h3 className="text-heading-100">{label}</h3>
            <p>{pool.url}</p>
            <p className="whitespace-pre-wrap">Username: {pool.username}</p>
            {pool.workerNaming ? (
              <p className="break-normal wrap-anywhere whitespace-pre-wrap">Worker naming: {pool.workerNaming}</p>
            ) : null}
            {pool.hasPassword !== undefined ? <p>{pool.hasPassword ? "Password saved" : "No password"}</p> : null}
          </div>
        );
      })}
    </div>
  );
}
export function ConfigurationDetails({
  equipment,
  pools,
  children,
}: {
  equipment: ReactNode;
  pools: ReadonlyArray<PoolDetails>;
  children?: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-6" data-dd-privacy="mask">
      {equipment}
      {children}
      <ConfigurationPools pools={pools} />
    </div>
  );
}
