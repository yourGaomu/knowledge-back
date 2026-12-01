import { useMemo } from 'react';
import { RouterProvider } from 'react-router';
import { Providers } from './providers';
import { createAppRouter } from './router';

export function App() {
  const router = useMemo(() => createAppRouter(), []);
  return (
    <Providers>
      <RouterProvider router={router} />
    </Providers>
  );
}

export default App;
