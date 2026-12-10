import { createContext, useContext, useEffect, useRef } from "react";

// The lock covers the workbench instead of replacing it (user 12-10): the
// workbench stays on the page, with its tabs and panes as they were. Locking
// ends every connection it holds (the backend cancels the unlock epoch), so
// while locked it reads nothing, and at unlock it connects again at once
// instead of waiting out a retry delay.
export const AccountLockContext = createContext(false);

// True while the lock covers the workbench.
export const useAccountLocked = () => useContext(AccountLockContext);

// useAfterUnlock calls back when the lock lifts off the workbench.
export function useAfterUnlock(callback) {
  const locked = useAccountLocked();
  const was = useRef(locked);
  const latest = useRef(callback);
  latest.current = callback;
  useEffect(() => {
    if (was.current && !locked) latest.current();
    was.current = locked;
  }, [locked]);
}
