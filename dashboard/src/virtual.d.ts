declare module "virtual:client" {
  const files: import("./handler").ClientFile[];
  export default files;
}
