import { onlineManager, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { fetchSession, type Session } from './workspace';

const SESSION_KEY = ['session'];

export function useSession() {
  const client = useQueryClient();
  const channel = useRef<BroadcastChannel | null>(null);
  const [verifying, setVerifying] = useState(() => !onlineManager.isOnline());
  const [identityVersion, setIdentityVersion] = useState(0);
  const query = useQuery({
    queryKey: SESSION_KEY,
    queryFn: ({ signal }) => fetchSession(signal),
    retry: false,
    refetchOnReconnect: false,
    refetchOnWindowFocus: 'always',
    refetchInterval: ({ state }) => (state.data?.user || state.error ? 30_000 : false),
  });

  // TanStack Query pauses offline without reporting an error. Hide private UI
  // immediately and ignore verification results from an earlier connection.
  const { refetch } = query;
  useEffect(() => {
    let generation = 0;
    const unsubscribe = onlineManager.subscribe((online) => {
      const current = ++generation;
      setVerifying(true);
      if (!online) {
        void client.cancelQueries({ queryKey: SESSION_KEY });
        return;
      }
      void refetch({ cancelRefetch: false }).then(() => {
        if (generation === current) setVerifying(false);
      });
    });
    return () => {
      generation++;
      unsubscribe();
    };
  }, [client, refetch]);

  useEffect(() => {
    if (typeof BroadcastChannel === 'undefined') return;
    const events = new BroadcastChannel('labherd-session');
    channel.current = events;
    events.onmessage = () => {
      // 标签页之间只传递变更信号。切换账号时先隐藏旧工作区，再向服务端取身份。
      setIdentityVersion((v) => v + 1);
      void client.resetQueries({ queryKey: SESSION_KEY });
    };
    return () => {
      events.close();
      channel.current = null;
    };
  }, [client]);

  async function update(session: Session) {
    await client.cancelQueries({ queryKey: SESSION_KEY });
    client.setQueryData(SESSION_KEY, session);
    channel.current?.postMessage('changed');
  }

  function revoke(userID: string) {
    if (client.getQueryData<Session>(SESSION_KEY)?.user?.id !== userID) return;
    // React may batch reset and an immediate same-account response into one render.
    setIdentityVersion((v) => v + 1);
    void client.resetQueries({ queryKey: SESSION_KEY });
  }

  return { ...query, verifying: verifying || query.isPaused, identityVersion, update, revoke };
}

export type SessionState = ReturnType<typeof useSession>;
