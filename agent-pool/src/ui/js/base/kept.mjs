// What this browser remembers of the page. Where storage is blocked, nothing is, and the page works all the same.

export function kept(key) {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;   // blocked
  }
}
/** Without a value, it is forgotten. */
export function keep(key, value) {
  try {
    if (value == null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // blocked, or full: nothing depends on it
  }
}
