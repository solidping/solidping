import { useEffect, useRef, useState, type ReactNode } from "react";
import { Check, ChevronsUpDown, Loader2, Search } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";

interface SearchComboboxProps<T extends { id: string }> {
  items: T[];
  currentId: string;
  onSelect: (item: T) => void;
  /** The texts the search looks in. */
  searchTexts: (item: T) => string[];
  renderItem: (item: T) => ReactNode;
  /** What the closed control shows; `placeholder` mutes it. */
  label: string;
  placeholder: boolean;
  searchPlaceholder: string;
  noneFound: string;
  /** Test ids: `<prefix>-combobox`, `<prefix>-search`, `<prefix>-option-<id>`. */
  testIdPrefix: string;
  disabled?: boolean;
  /** Shows a spinner instead of the chevron. */
  loading?: boolean;
}

/** Picks one channel or person of a chat workspace, with a search box. */
export function SearchCombobox<T extends { id: string }>({
  items,
  currentId,
  onSelect,
  searchTexts,
  renderItem,
  label,
  placeholder,
  searchPlaceholder,
  noneFound,
  testIdPrefix,
  disabled,
  loading,
}: SearchComboboxProps<T>) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const searchRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setTimeout(() => searchRef.current?.focus(), 0);
    }
  }, [open]);

  const needle = search.toLowerCase();
  const filtered = items.filter((item) =>
    searchTexts(item).some((text) => text.toLowerCase().includes(needle)),
  );

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          variant="outline"
          role="combobox"
          aria-expanded={open}
          disabled={disabled}
          className="w-full justify-between font-normal text-sm"
          data-testid={`${testIdPrefix}-combobox`}
        >
          <span className={cn(placeholder && "text-muted-foreground")}>{label}</span>
          {loading ? (
            <Loader2 className="ml-2 h-4 w-4 shrink-0 animate-spin" />
          ) : (
            <ChevronsUpDown className="ml-2 h-4 w-4 shrink-0 opacity-50" />
          )}
        </Button>
      </PopoverTrigger>
      <PopoverContent className="p-0 w-[280px]" align="start">
        <div className="flex items-center border-b px-3 py-2">
          <Search className="mr-2 h-4 w-4 shrink-0 opacity-50" />
          <input
            ref={searchRef}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={searchPlaceholder}
            className="flex h-8 w-full bg-transparent text-sm outline-none placeholder:text-muted-foreground"
            data-testid={`${testIdPrefix}-search`}
          />
        </div>
        <div className="max-h-56 overflow-y-auto p-1">
          {filtered.length === 0 ? (
            <div className="px-3 py-2 text-sm text-muted-foreground">{noneFound}</div>
          ) : (
            filtered.map((item) => (
              <button
                key={item.id}
                type="button"
                role="option"
                aria-selected={item.id === currentId}
                className={cn(
                  "flex w-full items-start gap-2 rounded-sm px-2 py-1.5 text-left text-sm hover:bg-accent cursor-pointer",
                  item.id === currentId && "bg-accent",
                )}
                onClick={() => {
                  onSelect(item);
                  setOpen(false);
                  setSearch("");
                }}
                data-testid={`${testIdPrefix}-option-${item.id}`}
              >
                <Check
                  className={cn(
                    "mt-0.5 h-4 w-4 shrink-0",
                    item.id === currentId ? "opacity-100" : "opacity-0",
                  )}
                />
                {renderItem(item)}
              </button>
            ))
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
