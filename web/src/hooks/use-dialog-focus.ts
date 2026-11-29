import { createContext, useContext, useRef } from 'react'

export const DialogTriggerContext = createContext<Element | null>(null)

export function useDialogFocus() {
  const inherited = useContext(DialogTriggerContext)
  const trigger = useRef(inherited ?? document.activeElement)
  return (event: Event) => {
    event.preventDefault()
    // A detail dialog may replace another dialog before its close event runs.
    if (document.querySelector('[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"]')) return
    if (trigger.current instanceof HTMLElement && trigger.current.isConnected) trigger.current.focus()
  }
}
