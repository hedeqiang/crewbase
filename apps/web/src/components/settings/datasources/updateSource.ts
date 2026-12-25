import { DataSourcesAPI, type DataSourceSaveReq, type DataSourceView } from "../../../api";
import { t } from "../../../i18n";
import { accessChanges, accessDraft } from "./access";

// PUT replaces the entire source. A dialog can stay open while another page
// revokes an agent. Check the ACL separately because timestamps use seconds.
export async function updateSource(source: DataSourceView, patch: Partial<DataSourceSaveReq>) {
  const { datasource: current } = await DataSourcesAPI.get(source.id);
  if (current.updatedAt !== source.updatedAt || accessChanges(accessDraft(source), accessDraft(current), []).changed) {
    throw new Error(t("ds.hub.conflict"));
  }
  return DataSourcesAPI.update(source.id, { ...current, ...patch });
}
