import { AlertDialog } from "radix-ui"
import type { ComponentProps, ReactNode } from "react"

import { Button } from "@/components/ui/button"

/** A button that asks before it acts. */
export function Confirm({
  title,
  text,
  action,
  onConfirm,
  children,
  ...props
}: { title: string; text: string; action: string; onConfirm: () => void; children: ReactNode } & Omit<ComponentProps<typeof Button>, "title">) {
  return (
    <AlertDialog.Root>
      <AlertDialog.Trigger asChild>
        <Button type="button" {...props}>
          {children}
        </Button>
      </AlertDialog.Trigger>
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 z-50 bg-black/40 animate-in fade-in" />
        <AlertDialog.Content className="fixed top-1/2 left-1/2 z-50 w-[calc(100%-2rem)] max-w-md -translate-1/2 overflow-hidden rounded-xl border bg-card shadow-xl animate-in fade-in zoom-in-95">
          <div className="space-y-2 p-6">
            <AlertDialog.Title className="text-lg font-semibold tracking-tight">{title}</AlertDialog.Title>
            <AlertDialog.Description className="text-sm text-muted-foreground">{text}</AlertDialog.Description>
          </div>
          <div className="flex justify-between gap-3 border-t bg-muted/50 px-6 py-4">
            <AlertDialog.Cancel asChild>
              <Button variant="outline">Cancel</Button>
            </AlertDialog.Cancel>
            <AlertDialog.Action asChild>
              <Button variant={props.variant === "destructive" ? "destructive" : "default"} onClick={onConfirm}>
                {action}
              </Button>
            </AlertDialog.Action>
          </div>
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
