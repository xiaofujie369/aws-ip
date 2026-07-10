export type User={id:string,email:string,role:'owner'|'operator'|'viewer',must_change_password:boolean};
const csrfKey='awsair.csrf';
const cookie=(name:string)=>document.cookie.split('; ').find(v=>v.startsWith(name+'='))?.slice(name.length+1)??'';
export async function api<T=any>(path:string,init:RequestInit={}):Promise<T>{const method=init.method??'GET';const headers=new Headers(init.headers);if(init.body)headers.set('Content-Type','application/json');if(!['GET','HEAD'].includes(method))headers.set('X-CSRF-Token',sessionStorage.getItem(csrfKey)??decodeURIComponent(cookie('awsair_csrf')));const r=await fetch('/api/v1'+path,{...init,headers,credentials:'include'});if(r.status===204)return undefined as T;const data=await r.json().catch(()=>({}));if(!r.ok)throw new Error(data?.error?.message??`HTTP ${r.status}`);return data as T}
export async function login(email:string,password:string){const r=await fetch('/api/v1/auth/login',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({email,password}),credentials:'include'});const data=await r.json();if(!r.ok)throw new Error(data?.error?.message??'Login failed');sessionStorage.setItem(csrfKey,data.csrf_token);return data.user as User}
export function idempotency(){return crypto.randomUUID()}
export function clearAuth(){sessionStorage.removeItem(csrfKey)}
