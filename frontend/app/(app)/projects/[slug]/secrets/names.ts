// Mirrors backend/internal/runnerapi ValidSecretName, MaxSecretValue.
export const SECRET_NAME = /^[A-Z][A-Z0-9_]{0,99}$/;
export const MAX_SECRET_VALUE = 16 << 10;

/** Why a value is refused, or "" when the API will take it: 1..16 KiB of UTF-8, no NUL. */
export function secretValueError(value: string): string {
  if (value === "") return "Paste the value.";
  if (value.includes("\0")) return "The value cannot hold a NUL character.";
  if (new TextEncoder().encode(value).length > MAX_SECRET_VALUE) return "Keep the value under 16 KiB.";
  return "";
}

/** The names in a runner's "missing project secrets: A, B. …" task detail; [] for any other detail. */
export function missingSecretNames(detail: string): string[] {
  const m = /missing project secrets: ([A-Z0-9_, ]+)/.exec(detail);
  if (!m?.[1]) return [];
  return m[1].split(",").map((n) => n.trim()).filter((n) => SECRET_NAME.test(n));
}
