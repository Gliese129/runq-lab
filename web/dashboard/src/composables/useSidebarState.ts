import { ref } from 'vue'

const STORAGE_KEY = 'runq-sidebar-collapsed'

function readInitial(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'true'
  } catch {
    return false
  }
}

const collapsed = ref(readInitial())

export function useSidebarState() {
  function setCollapsed(next: boolean) {
    collapsed.value = next
    try {
      localStorage.setItem(STORAGE_KEY, String(next))
    } catch {
      /* private mode */
    }
  }

  function toggleCollapse() {
    setCollapsed(!collapsed.value)
  }

  return { collapsed, setCollapsed, toggleCollapse }
}
