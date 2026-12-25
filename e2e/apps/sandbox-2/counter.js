/** The next count after a press. */
export function next(count, step = 1) {
  return count + step
}

if (typeof document !== 'undefined') {
  const out = document.getElementById('count')
  document.getElementById('add').addEventListener('click', () => {
    out.textContent = String(next(Number(out.textContent)))
  })
}
