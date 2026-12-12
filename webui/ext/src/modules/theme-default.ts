// Seed dark mode before mode-watcher loads. mode-watcher persists "system" on import,
// which renders white on light-themed devices. The popup toggle only ever stores
// "light" or "dark", so "system" here always means "never chosen".
const key = 'mode-watcher-mode';
const stored = localStorage.getItem(key);
if (stored === null || stored === 'system') {
  localStorage.setItem(key, 'dark');
}
