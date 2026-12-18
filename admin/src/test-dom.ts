import { GlobalRegistrator } from '@happy-dom/global-registrator';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
await GlobalRegistrator.register({ url: 'http://localhost/' });
