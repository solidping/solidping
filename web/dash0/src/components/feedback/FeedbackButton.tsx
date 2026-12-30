import { Bug } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { ShortcutKeys } from "./ShortcutKeys";

interface FeedbackButtonProps {
  onClick: () => void;
  isCapturing?: boolean;
}

export function FeedbackButton({ onClick, isCapturing }: FeedbackButtonProps) {
  const { t } = useTranslation("feedback");

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          data-testid="feedback-button"
          onClick={onClick}
          disabled={isCapturing}
          aria-label={t("trigger_title")}
          aria-keyshortcuts="Control+Shift+B Meta+Shift+B"
          className="inline-flex items-center justify-center rounded-md text-sm font-medium ring-offset-background transition-colors hover:bg-accent hover:text-accent-foreground h-9 w-9 disabled:opacity-50"
        >
          <Bug className="h-4 w-4" />
        </button>
      </TooltipTrigger>
      {/* Skipped by the capture: it may still be fading out when it starts. */}
      <TooltipContent data-testid="feedback-tooltip" data-feedback-skip="1">
        <span className="flex items-center gap-2">
          {t("trigger_title")}
          <ShortcutKeys />
        </span>
      </TooltipContent>
    </Tooltip>
  );
}
