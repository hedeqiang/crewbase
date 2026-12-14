import { ChevronLeft, ChevronRight } from "lucide-react";
import { t } from "../../i18n";

interface PageRange {
  start: number;
  end: number;
  total: number;
  page: number;
  change: (page: number) => void;
}

export function ResultPager({ start, end, total, page, change }: PageRange) {
  if (page === 0 && end === total) return null;
  return (
    <div className="ds-pages">
      <button type="button" className="ib" aria-label={t("ds.res.prevPage")} disabled={page === 0} onClick={() => change(page - 1)}><ChevronLeft size={15} /></button>
      <span aria-live="polite">{t("ds.res.range", { start: start + 1, end, total })}</span>
      <button type="button" className="ib" aria-label={t("ds.res.nextPage")} disabled={end >= total} onClick={() => change(page + 1)}><ChevronRight size={15} /></button>
    </div>
  );
}
