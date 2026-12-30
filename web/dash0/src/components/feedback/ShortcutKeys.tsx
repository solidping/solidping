import { Kbd } from "@/components/ui/kbd";

// The shortcut handled by useFeedback, in the notation of the `?` dialog.
const KEYS = ["Ctrl/Cmd", "Shift", "B"];

/** The keys that open the bug report from anywhere on the page. */
export function ShortcutKeys() {
  return (
    <span className="inline-flex items-center gap-1 align-middle" data-testid="feedback-shortcut">
      {KEYS.map((key) => (
        <Kbd key={key}>{key}</Kbd>
      ))}
    </span>
  );
}
