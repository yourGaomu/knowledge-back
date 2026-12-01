import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { App as AntdApp, ConfigProvider } from 'antd';
import zhCN from 'antd/locale/zh_CN';
import dayjs from 'dayjs';
import 'dayjs/locale/zh-cn';
import relativeTime from 'dayjs/plugin/relativeTime';
import { useEffect, type ReactNode } from 'react';
import { api, ApiError, configureHttp, isRetryable, qk } from '@/api';
import { t } from '@/locales/zh-CN';
import { useSessionStore } from '@/stores/session';

dayjs.extend(relativeTime);
dayjs.locale('zh-cn');

export function createAppQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 15_000,
        gcTime: 5 * 60_000,
        refetchOnWindowFocus: true,
        retry: (count, err) => isRetryable(err) && count < 2,
      },
      mutations: {
        retry: 0,
      },
    },
  });
}

const defaultQueryClient = createAppQueryClient();
const SESSION_CHANNEL = 'mk-session';

export function broadcastSessionLogout(): void {
  if (typeof BroadcastChannel === 'undefined') return;
  try {
    const ch = new BroadcastChannel(SESSION_CHANNEL);
    ch.postMessage('logout');
    ch.close();
  } catch {
    // ignore environments restricting BroadcastChannel
  }
}

function SessionBootstrap({
  children,
  onAuthRedirect,
}: {
  children: ReactNode;
  onAuthRedirect: () => void;
}) {
  const { message } = AntdApp.useApp();
  const setSession = useSessionStore((s) => s.setSession);
  const clearSession = useSessionStore((s) => s.clearSession);

  useEffect(() => {
    configureHttp({
      getCsrfToken: () => useSessionStore.getState().csrfToken,
      onUnauthenticated: () => {
        const hadUser = Boolean(useSessionStore.getState().user);
        clearSession();
        defaultQueryClient.clear();
        if (hadUser) {
          message.warning(t.auth.sessionExpired);
        }
        onAuthRedirect();
      },
    });
  }, [clearSession, message, onAuthRedirect]);

  useEffect(() => {
    if (typeof BroadcastChannel === 'undefined') return;
    const ch = new BroadcastChannel(SESSION_CHANNEL);
    ch.onmessage = (ev: MessageEvent) => {
      if (ev.data === 'logout') {
        clearSession();
        defaultQueryClient.clear();
        onAuthRedirect();
      }
    };
    return () => {
      ch.close();
    };
  }, [clearSession, onAuthRedirect]);

  const meQuery = useQuery({
    queryKey: qk.me,
    queryFn: () => api.authApi.me(),
    retry: (count, err) => {
      if (err instanceof ApiError && err.status === 401) return false;
      return isRetryable(err) && count < 1;
    },
  });

  useEffect(() => {
    if (meQuery.isSuccess && meQuery.data) {
      setSession(meQuery.data);
    } else if (meQuery.isError) {
      clearSession();
    }
  }, [clearSession, meQuery.data, meQuery.isError, meQuery.isSuccess, setSession]);

  return <>{children}</>;
}

export function Providers({
  children,
  queryClient = defaultQueryClient,
  onAuthRedirect = () => {
    const p = window.location.pathname;
    const isPublicPath =
      p === '/' ||
      p === '/login' ||
      p.startsWith('/invite/') ||
      p === '/forgot-password' ||
      p === '/reset-password';
    if (!isPublicPath) {
      const target = `${p}${window.location.search}`;
      window.location.assign(`/login?redirect=${encodeURIComponent(target)}`);
    }
  },
}: {
  children: ReactNode;
  queryClient?: QueryClient;
  onAuthRedirect?: () => void;
}) {
  return (
    <QueryClientProvider client={queryClient}>
      <ConfigProvider
        locale={zhCN}
        theme={{
          token: {
            colorPrimary: '#1e1e1e',
            colorLink: '#1e1e1e',
            colorLinkHover: '#d45bb6',
            colorBgLayout: '#fefefe',
            colorBgContainer: '#ffffff',
            colorBorder: '#cfcfcf',
            colorBorderSecondary: '#e4e4e4',
            colorSuccess: '#03aa5c',
            borderRadius: 0,
            borderRadiusLG: 0,
            borderRadiusSM: 0,
            controlHeight: 36,
            fontSize: 14,
            fontFamily:
              "'Space Grotesk', 'Noto Sans SC', -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif",
          },
          components: {
            Layout: {
              headerBg: '#fefefe',
              siderBg: '#1e1e1e',
              bodyBg: '#fefefe',
            },
            Card: {
              borderRadiusLG: 0,
            },
            Menu: {
              itemBorderRadius: 0,
              darkItemBg: 'transparent',
              darkItemSelectedBg: '#f386a1',
              darkItemSelectedColor: '#1e1e1e',
            },
            Table: {
              headerBg: '#f4f4f4',
              borderColor: '#dcdcdc',
              headerBorderRadius: 0,
            },
            Button: {
              primaryShadow: 'none',
              defaultShadow: 'none',
              borderRadius: 0,
            },
            Tag: {
              borderRadiusSM: 0,
            },
            Modal: {
              borderRadiusLG: 0,
            },
          },
        }}
      >
        <AntdApp>
          <SessionBootstrap onAuthRedirect={onAuthRedirect}>{children}</SessionBootstrap>
        </AntdApp>
      </ConfigProvider>
    </QueryClientProvider>
  );
}
