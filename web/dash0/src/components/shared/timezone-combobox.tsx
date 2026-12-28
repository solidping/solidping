import { useMemo, useState } from "react";
import { Command } from "cmdk";
import { Check, ChevronsUpDown } from "lucide-react";

import {
  supportedTimezones,
  timezoneOptions,
} from "@/lib/maintenance-window-timezone";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { cn } from "@/lib/utils";

// Shared searchable IANA timezone combobox (on-call schedules and one-time
// maintenance windows). Defaults and reset behavior live in the callers; this
// component only renders the list + search.

export interface TimezoneComboboxProps {
  id?: string;
  value: string;
  onChange: (next: string) => void;
  placeholder: string;
  searchPlaceholder: string;
  emptyLabel: string;
  /** Stable hook for tests / page-level selectors. */
  testId?: string;
}

export function TimezoneCombobox({
  id,
  value,
  onChange,
  placeholder,
  searchPlaceholder,
  emptyLabel,
  testId,
}: TimezoneComboboxProps) {
  const [open, setOpen] = useState(false);
  const timezones = useMemo(
    () => timezoneOptions(supportedTimezones(), value),
    [value],
  );

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          id={id}
          type="button"
          variant="outline"
          role="combobox"
          aria-expanded={open}
          className="w-full justify-between font-normal"
          data-testid={testId}
        >
          <span className={cn(!value && "text-muted-foreground")}>
            {value || placeholder}
          </span>
          <ChevronsUpDown className="ml-2 h-4 w-4 shrink-0 opacity-50" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        className="w-[--radix-popover-trigger-width] p-0"
        align="start"
      >
        <Command>
          <Command.Input
            placeholder={searchPlaceholder}
            className="flex h-9 w-full border-b bg-transparent px-3 py-2 text-sm outline-none placeholder:text-muted-foreground"
          />
          <Command.List className="max-h-64 overflow-y-auto p-1">
            <Command.Empty className="px-3 py-6 text-center text-sm text-muted-foreground">
              {emptyLabel}
            </Command.Empty>
            {timezones.map((tz) => (
              <Command.Item
                key={tz}
                value={tz}
                onSelect={() => {
                  onChange(tz);
                  setOpen(false);
                }}
                className="flex cursor-pointer items-center gap-2 rounded-sm px-2 py-1.5 text-sm aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <Check
                  className={cn(
                    "h-4 w-4 shrink-0",
                    value === tz ? "opacity-100" : "opacity-0",
                  )}
                />
                <span>{tz}</span>
              </Command.Item>
            ))}
          </Command.List>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
