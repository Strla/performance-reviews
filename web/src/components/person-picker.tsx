import { useMemo } from 'react'
import type { PersonOutput } from '@/api/gen/model'
import { Combobox, ComboboxContent, ComboboxEmpty, ComboboxInput, ComboboxItem, ComboboxList } from '@/components/ui/combobox'
import { matchesSearch, nameCollator } from '@/lib/people'

// The most people the list shows at once: typing narrows it down. Base UI suggests memoized items without
// virtualization up to about a thousand.
const shownAtOnce = 50

// Picks one of people by name, email address or job title, ignoring letter case and diacritics. The value is the
// person's ID, or '' for no one; the clear button empties it. Put it inside a FormField, whose label labels the
// input.
export function PersonPicker({
  people,
  value,
  onChange,
  placeholder,
  nobodyFound,
  disabled,
}: {
  people: PersonOutput[]
  value: string
  onChange: (id: string) => void
  placeholder: string
  nobodyFound: string
  disabled?: boolean
}) {
  const sorted = useMemo(() => [...people].sort((a, b) => nameCollator.compare(a.name, b.name)), [people])
  const selected = sorted.find(({ id }) => id === value) ?? null

  return (
    <Combobox<PersonOutput | null>
      items={sorted}
      value={selected}
      onValueChange={(person) => onChange(person?.id ?? '')}
      itemToStringLabel={(person) => person?.name ?? ''}
      isItemEqualToValue={(a, b) => a?.id === b?.id}
      filter={(person, query) => person !== null && matchesSearch(person, query)}
      limit={shownAtOnce}
      disabled={disabled}
    >
      <ComboboxInput placeholder={placeholder} showClear={selected !== null} disabled={disabled} />
      <ComboboxContent>
        <ComboboxEmpty>{nobodyFound}</ComboboxEmpty>
        <ComboboxList>
          {(person: PersonOutput) => (
            <ComboboxItem key={person.id} value={person}>
              <span className="flex min-w-0 flex-col">
                <span className="truncate">{person.name}</span>
                {person.title && <span className="truncate text-xs text-muted-foreground">{person.title}</span>}
              </span>
            </ComboboxItem>
          )}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  )
}
