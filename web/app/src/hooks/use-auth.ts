import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, statusOf } from "@/lib/api";
import { resolveDisplayTimeZone, setDisplayTimeZone } from "@/lib/time";

/** Who is signed in. `user` is null when signed out, undefined while asking. */
export function useAuth() {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["me"],
    queryFn: async () => {
      try {
        const me = await api.me();
        // Before the data lands, so the first render already formats in it.
        setDisplayTimeZone(resolveDisplayTimeZone(me.time_zone));
        return me;
      } catch (e) {
        if (statusOf(e) === 401) return null;
        throw e;
      }
    },
    staleTime: 60_000,
    retry: false,
  });
  return {
    me: q.data,
    loading: q.isLoading,
    error: q.error,
    async logout() {
      await api.logout().catch(() => undefined);
      qc.clear();
      qc.setQueryData(["me"], null);
    },
  };
}
