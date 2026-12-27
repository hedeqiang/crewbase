import { API } from "../api";
import { t } from "../i18n";
import { artifactURLAt } from "./previewUrl";

/** Cards, preview events and browser links all survive a runtime restart. */
export async function resolveArtifactURL(source: string, saved: string, external = false): Promise<string> {
  if (source !== "artideck" && source !== "open-artifact") return saved;
  const st = source === "artideck" ? await API.artideck() : await API.openArtifact();
  const home = external && "externalUrl" in st ? st.externalUrl : st.homeUrl;
  const url = st.enabled && st.running && home && artifactURLAt(saved, home);
  if (!url) throw new Error(st.error || t("artifact.unavailable"));
  return url;
}
