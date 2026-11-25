import { computed, onScopeDispose, ref, toValue, watch, type MaybeRefOrGetter } from 'vue'

// At most three bands share the screen: the navigation, the page's list and
// a side panel. A page whose third band is showing and whose list would be
// squeezed asks for the navigation's room; the layout then shows the
// navigation as its icon rail until the page stops asking. Pages decide
// when (they know how wide their list needs to be); the layout only obeys.

const asking = ref(0)

/** Whether some page on screen wants the navigation's room right now. */
export const navRoomWanted = computed(() => asking.value > 0)

/** Ask for the navigation's room while `wanted` holds (and the calling
 *  component lives). */
export function useNavRoom(wanted: MaybeRefOrGetter<boolean>) {
  let mine = false
  const set = (on: boolean) => {
    if (on === mine) return
    mine = on
    asking.value += on ? 1 : -1
  }
  watch(() => toValue(wanted), set, { immediate: true })
  onScopeDispose(() => set(false))
}

/** Below this window width a page with a side panel (or a sidebar of its
 *  own) beside a wide table asks for the navigation's room. */
export const NAV_ROOM_BELOW = 1680
