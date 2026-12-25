import * as React from "react"
import { useQuery } from "@apollo/client/react"
import { ChevronDown } from "lucide-react"

import { SEARCH_DIRECTORY } from "@/components/modals/share/shareQueries"
import { Button } from "@/components/ui/button"
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover"
import { useAuth } from "@/contexts/AuthContext"
import { useDebouncedValue } from "@/hooks/useDebouncedValue"
import { MODIFIED, PLACES, TYPES, type Filters } from "./searchFilters"

interface Props {
  filters: Filters
  onChange: (filters: Filters) => void
  /** The shared drive that is open. */
  drive?: { id: string; name: string }
  /** What gets the focus after a choice. */
  input: React.RefObject<HTMLInputElement | null>
}

export function SearchFilterBar({ filters, onChange, drive, input }: Props) {
  const places = drive
    ? [{ value: drive.id, label: drive.name }, ...PLACES]
    : PLACES
  return (
    <div
      className="flex flex-wrap items-center gap-1.5 px-3 pt-3 pb-2"
      // The list of results listens to the same keys.
      onKeyDown={(e) => {
        if (e.key !== "Escape" && e.key !== "Tab") e.stopPropagation()
      }}
    >
      <FilterMenu
        name="Type"
        any="Any type"
        options={TYPES}
        value={filters.type}
        onChange={(type) => onChange({ ...filters, type })}
        input={input}
      />
      <FilterMenu
        name="Modified"
        any="Any time"
        options={MODIFIED}
        value={filters.modified}
        onChange={(modified) => onChange({ ...filters, modified })}
        input={input}
      />
      <FilterMenu
        name="Where"
        any="Everywhere"
        options={places}
        value={filters.place}
        onChange={(place) => onChange({ ...filters, place })}
        input={input}
      />
      <OwnerMenu
        owner={filters.owner}
        onChange={(owner) => onChange({ ...filters, owner })}
        input={input}
      />
      {Object.values(filters).some(Boolean) && (
        <Button
          variant="ghost"
          size="sm"
          onClick={() => {
            onChange({})
            input.current?.focus()
          }}
        >
          Clear
        </Button>
      )}
    </div>
  )
}

/** The button of a menu. It says what was chosen. */
function filterButton(name: string, chosen?: string) {
  return (
    <Button
      variant={chosen ? "secondary" : "outline"}
      size="sm"
      aria-label={chosen ? `${name}: ${chosen}` : name}
    >
      <span className="max-w-40 truncate">{chosen ?? name}</span>
      <ChevronDown className="opacity-60" />
    </Button>
  )
}

function FilterMenu<T extends string>({
  name,
  any,
  options,
  value,
  onChange,
  input,
}: {
  name: string
  any: string
  options: readonly { value: T; label: string }[]
  value?: T
  onChange: (value?: T) => void
  input: Props["input"]
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={filterButton(
          name,
          options.find((o) => o.value === value)?.label
        )}
      />
      <DropdownMenuContent finalFocus={input} className="w-auto">
        <DropdownMenuRadioGroup
          value={value ?? ""}
          onValueChange={(v: T | "") => onChange(v || undefined)}
        >
          {[{ value: "", label: any }, ...options].map((o) => (
            <DropdownMenuRadioItem key={o.value} value={o.value} closeOnClick>
              {o.label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function OwnerMenu({
  owner,
  onChange,
  input,
}: {
  owner: Filters["owner"]
  onChange: (owner: Filters["owner"]) => void
  input: Props["input"]
}) {
  const { user } = useAuth()
  const [open, setOpen] = React.useState(false)
  const [text, setText] = React.useState("")
  const query = useDebouncedValue(text.trim(), 200)
  const { data, loading } = useQuery(SEARCH_DIRECTORY, {
    variables: { query, first: 8 },
    skip: query.length < 2,
  })
  const people =
    query.length < 2
      ? []
      : (data?.searchDirectory ?? []).filter(
          (s) => s.type === "USER" && s.id !== user?.user_id
        )
  const choose = (next: Filters["owner"]) => {
    onChange(next)
    setOpen(false)
    setText("")
  }

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger render={filterButton("Owner", owner?.name)} />
      <PopoverContent align="start" finalFocus={input} className="p-0">
        <Command label="Owner" shouldFilter={false} vimBindings={false}>
          <CommandInput
            placeholder="Find a person"
            value={text}
            onValueChange={setText}
          />
          <CommandList>
            <CommandGroup>
              {!text.trim() && (
                <>
                  <CommandItem
                    value="anyone"
                    data-checked={!owner}
                    onSelect={() => choose(undefined)}
                  >
                    Anyone
                  </CommandItem>
                  {user && (
                    <CommandItem
                      value="me"
                      data-checked={owner?.id === user.user_id}
                      onSelect={() => choose({ id: user.user_id, name: "Me" })}
                    >
                      Me
                    </CommandItem>
                  )}
                </>
              )}
              {people.map((p) => (
                <CommandItem
                  key={p.id}
                  value={p.id}
                  data-checked={owner?.id === p.id}
                  onSelect={() => choose({ id: p.id, name: p.name })}
                >
                  <span className="min-w-0">
                    <span className="block truncate">{p.name}</span>
                    <span className="block truncate text-xs font-normal text-muted-foreground">
                      {p.email}
                    </span>
                  </span>
                </CommandItem>
              ))}
            </CommandGroup>
            {text.trim() && (
              <CommandEmpty>
                {loading || query !== text.trim()
                  ? "Searching…"
                  : query.length < 2
                    ? "Type two letters or more"
                    : "No one found"}
              </CommandEmpty>
            )}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
