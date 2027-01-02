// Lightweight capability probe kept in the boot chunk so the full audio
// recording / WAV encoding / speech synthesis module (`voice.ts`) only loads
// when the user clicks dictation or read aloud.

import { apiFetch } from "./tunnel";
import { getToken } from "./api";

type RecCtor = new () => unknown;

function speechRecognitionCtor(): RecCtor | null {
  const w = window as unknown as { SpeechRecognition?: RecCtor; webkitSpeechRecognition?: RecCtor };
  return w.SpeechRecognition || w.webkitSpeechRecognition || null;
}

let cloud = false;
let checked = 0;

export function voiceAuthHeaders(extra: Record<string, string> = {}): Record<string, string> {
  const tok = getToken();
  return tok ? { ...extra, Authorization: `Bearer ${tok}` } : extra;
}

/** Refreshes whether cloud speech is available (at most once a minute). */
export async function primeVoice(force = false): Promise<boolean> {
  if (!force && Date.now() - checked < 60_000) return cloud;
  checked = Date.now();
  try {
    const res = await apiFetch("/api/voice", { headers: voiceAuthHeaders() });
    cloud = res.ok && !!(await res.json())?.cloud;
  } catch {
    cloud = false;
  }
  return cloud;
}

export function hasCloudVoice(): boolean {
  return cloud;
}

export function cloudVoice(): boolean {
  return cloud && !!navigator.mediaDevices?.getUserMedia;
}

export function dictationSupported(): boolean {
  return cloudVoice() || !!speechRecognitionCtor();
}

export function speakSupported(): boolean {
  return cloud || "speechSynthesis" in window;
}
