import { t } from "../../i18n";
import { Skeleton } from "../Skeleton";

interface Props {
  error: string;
  retry: () => void;
  kind?: "rows" | "lines";
  n?: number;
}

export function SettingsLoading({ error, retry, kind = "rows", n }: Props) {
  if (!error) return <Skeleton kind={kind} n={n} />;
  return (
    <div className="sbox">
      <div className="srow">
        <span className="g">
          <span className="small errt">{error}</span>
        </span>
        <span className="c">
          <button type="button" className="btn sm" onClick={retry}>
            {t("common.retry")}
          </button>
        </span>
      </div>
    </div>
  );
}
