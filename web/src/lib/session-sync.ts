// Notifications contain no credentials or authority: receivers recheck the
// shared cookie with the server instead of trusting another tab's timestamps.
let channel: BroadcastChannel | undefined

export function startSessionSync(check: () => void) {
  if (typeof BroadcastChannel === 'undefined') return () => {}
  try {
    const current = new BroadcastChannel('signplex:session')
    channel = current
    current.onmessage = event => { if (event.data === 'changed') check() }
    return () => {
      if (channel === current) channel = undefined
      current.close()
    }
  } catch {
    return () => {}
  }
}

export function publishSessionChange() {
  channel?.postMessage('changed')
}
