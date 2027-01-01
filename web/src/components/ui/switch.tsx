import { Switch as Primitive } from "radix-ui"
import { useId, type ReactNode } from "react"

export function Switch({
  label,
  hint,
  ...props
}: { label: ReactNode; hint?: ReactNode; checked: boolean; disabled?: boolean; onCheckedChange: (on: boolean) => void }) {
  const id = useId()
  return (
    <div className="flex items-start gap-3">
      <Primitive.Root
        id={id}
        className="mt-0.5 inline-flex h-5 w-9 shrink-0 items-center rounded-full bg-input p-0.5 transition-colors outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:opacity-50 data-[state=checked]:bg-primary"
        {...props}
      >
        <Primitive.Thumb className="block size-4 rounded-full bg-white shadow-sm transition-transform data-[state=checked]:translate-x-4" />
      </Primitive.Root>
      <label htmlFor={id} className="text-sm">
        <span className="font-medium">{label}</span>
        {hint && <span className="mt-0.5 block max-w-prose text-muted-foreground">{hint}</span>}
      </label>
    </div>
  )
}
